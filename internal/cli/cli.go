package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Kut1nashi/wtmux/internal/config"
	"github.com/Kut1nashi/wtmux/internal/gitwt"
	"github.com/Kut1nashi/wtmux/internal/lockcheck"
	"github.com/Kut1nashi/wtmux/internal/state"
	"github.com/Kut1nashi/wtmux/internal/terminal"
)

const Version = "0.1.0"

// Execute runs wtmux using the real Windows Terminal launcher.
func Execute(args []string, stdout, stderr io.Writer) int {
	return ExecuteWithLauncher(args, stdout, stderr, terminal.NewRealLauncher())
}

// ExecuteWithLauncher runs wtmux with an injectable terminal launcher (used in tests).
func ExecuteWithLauncher(args []string, stdout, stderr io.Writer, launcher terminal.Launcher) int {
	if launcher == nil {
		launcher = terminal.NewRealLauncher()
	}
	if len(args) == 0 {
		printHelp(stdout)
		return 0
	}

	cmd := args[0]
	rest := args[1:]

	switch cmd {
	case "init":
		return cmdInit(rest, stdout, stderr)
	case "add":
		return cmdAdd(rest, stdout, stderr, launcher)
	case "list", "ls":
		return cmdList(rest, stdout, stderr)
	case "open":
		return cmdOpen(rest, stdout, stderr, launcher)
	case "status":
		return cmdStatus(rest, stdout, stderr)
	case "merge":
		return cmdMerge(rest, stdout, stderr)
	case "remove", "rm":
		return cmdRemove(rest, stdout, stderr)
	case "clean":
		return cmdClean(rest, stdout, stderr)
	case "doctor":
		return cmdDoctor(rest, stdout, stderr)
	case "hook-snippet", "hooks":
		return cmdHookSnippet(rest, stdout, stderr)
	case "version", "-v", "--version":
		fmt.Fprintf(stdout, "wtmux %s\n", Version)
		return 0
	case "help", "-h", "--help":
		printHelp(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "wtmux: unknown command %q\nRun 'wtmux help' for usage.\n", cmd)
		return 2
	}
}

func printHelp(w io.Writer) {
	fmt.Fprintf(w, `wtmux %s — Git worktree + Windows Terminal orchestrator for parallel AI coding

Usage:
  wtmux <command> [arguments] [flags]

Commands:
  init            Create a commented .wtmux.toml configuration template
  add <branch>    Create/attach a worktree, copy ignored files, run setup, open WT tab/pane
  list (ls)       Show all worktrees with agent status, dirty count, ahead/behind, commit
  open <branch>   Open an existing worktree in Windows Terminal (tab/split-h/split-v)
  status          Update agent status for a branch (auto-detects current worktree if omitted)
  merge <branch>  Merge branch into base (--squash / --rebase / --clean / --delete-branch)
  remove (rm)     Remove a worktree (auto-runs Windows Restart Manager lock check on failure)
  clean           Batch-remove merged worktrees and prune stale state entries
  doctor          Verify git, wt.exe, .wtmux.toml, and optionally scan worktree file locks
  hook-snippet    Print ready-to-paste hook snippets for claude, codex, or generic agents
  version         Print version
  help            Show this help message
`, Version)
}

func cmdInit(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	force := fs.Bool("force", false, "overwrite existing .wtmux.toml")
	base := fs.String("base", "", "default base_branch value")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return 2
	}

	repo, err := gitwt.LocateRepo("")
	if err != nil {
		fmt.Fprintf(stderr, "wtmux init: %v\n", err)
		return 1
	}
	baseBranch := *base
	if baseBranch == "" {
		baseBranch = repo.ResolveBaseBranch(config.Default(), "")
	}
	path, err := config.SaveTemplate(repo.MainRoot, baseBranch, *force)
	if err != nil {
		fmt.Fprintf(stderr, "wtmux init: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Created %s (base_branch=%q)\n", path, baseBranch)
	return 0
}

type addJSONOutput struct {
	*gitwt.AddResult
	Terminal *terminal.LaunchResult `json:"terminal,omitempty"`
}

func cmdAdd(args []string, stdout, stderr io.Writer, launcher terminal.Launcher) int {
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	fs.SetOutput(stderr)
	base := fs.String("base", "", "base ref/branch to create the new branch from")
	command := fs.String("cmd", "", "command/agent to launch in the opened terminal")
	layout := fs.String("layout", "", "terminal layout: tab | split-h | split-v")
	shell := fs.String("shell", "", "shell: powershell | pwsh | cmd")
	noCopy := fs.Bool("no-copy", false, "skip copying copy_files")
	noSetup := fs.Bool("no-setup", false, "skip running setup_commands")
	noOpen := fs.Bool("no-open", false, "do not launch Windows Terminal")
	printCmd := fs.Bool("print-cmd", false, "print terminal command without launching")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return 2
	}

	pos := fs.Args()
	if len(pos) < 1 {
		fmt.Fprintln(stderr, "wtmux add: missing required <branch> argument")
		return 2
	}
	branch := pos[0]

	repo, err := gitwt.LocateRepo("")
	if err != nil {
		fmt.Fprintf(stderr, "wtmux add: %v\n", err)
		return 1
	}
	cfg, _, err := config.Load(repo.MainRoot)
	if err != nil {
		fmt.Fprintf(stderr, "wtmux add: %v\n", err)
		return 1
	}

	resolvedBase := repo.ResolveBaseBranch(cfg, *base)
	res, err := repo.Add(gitwt.AddOptions{
		Branch:        branch,
		BaseRef:       resolvedBase,
		WorktreeRoot:  cfg.WorktreeRoot,
		CopyFiles:     cfg.CopyFiles,
		SetupCommands: cfg.SetupCommands,
		NoCopy:        *noCopy,
		NoSetup:       *noSetup,
	})
	if err != nil {
		fmt.Fprintf(stderr, "wtmux add: %v\n", err)
		return 1
	}

	// Record initial idle state.
	store := state.NewStore(repo.GitCommonDir)
	_, _ = store.Set(branch, state.StatusIdle, "", "worktree ready")

	chosenLayout := cfg.DefaultLayout
	if strings.TrimSpace(*layout) != "" {
		chosenLayout = *layout
	}
	chosenShell := cfg.DefaultShell
	if strings.TrimSpace(*shell) != "" {
		chosenShell = *shell
	}
	chosenCmd := cfg.AgentCommand
	if strings.TrimSpace(*command) != "" {
		chosenCmd = *command
	}

	termRes, termErr := launcher.Launch(terminal.LaunchRequest{
		Branch:       branch,
		WorktreePath: res.Path,
		Layout:       chosenLayout,
		Shell:        chosenShell,
		Command:      chosenCmd,
		PrintOnly:    *printCmd,
		NoOpen:       *noOpen,
	})
	if termErr != nil {
		fmt.Fprintf(stderr, "wtmux add: worktree created at %s, but terminal launch failed: %v\n", res.Path, termErr)
		return 1
	}

	if *asJSON {
		return writeJSON(stdout, addJSONOutput{AddResult: res, Terminal: termRes})
	}

	if res.CreatedBranch {
		fmt.Fprintf(stdout, "Created worktree %s (new branch %s from %s)\n", res.Path, res.Branch, res.BaseRef)
	} else {
		fmt.Fprintf(stdout, "Attached worktree %s (existing branch %s)\n", res.Path, res.Branch)
	}
	if len(res.CopiedFiles) > 0 {
		fmt.Fprintf(stdout, "Copied files: %s\n", strings.Join(res.CopiedFiles, ", "))
	}
	if len(res.SetupRan) > 0 {
		fmt.Fprintf(stdout, "Setup commands completed: %d\n", len(res.SetupRan))
	}
	if *printCmd && termRes != nil {
		fmt.Fprintf(stdout, "%s\n", termRes.FormattedCmd)
	} else if termRes != nil && termRes.Launched {
		fmt.Fprintf(stdout, "Opened terminal (%s): %s\n", termRes.Backend, termRes.FormattedCmd)
	}
	return 0
}

type listItemOutput struct {
	Branch            string `json:"branch"`
	Path              string `json:"path"`
	IsMain            bool   `json:"is_main"`
	Detached          bool   `json:"detached"`
	Exists            bool   `json:"exists"`
	Status            string `json:"status"`
	Badge             string `json:"badge"`
	Agent             string `json:"agent,omitempty"`
	Note              string `json:"note,omitempty"`
	UpdatedAt         string `json:"updated_at,omitempty"`
	DirtyCount        int    `json:"dirty_count"`
	Ahead             int    `json:"ahead"`
	Behind            int    `json:"behind"`
	LastCommitHash    string `json:"last_commit_hash,omitempty"`
	LastCommitSubject string `json:"last_commit_subject,omitempty"`
}

func cmdList(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "output JSON")
	noColor := fs.Bool("no-color", false, "disable ANSI color codes")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return 2
	}

	repo, err := gitwt.LocateRepo("")
	if err != nil {
		fmt.Fprintf(stderr, "wtmux list: %v\n", err)
		return 1
	}
	cfg, _, err := config.Load(repo.MainRoot)
	if err != nil {
		fmt.Fprintf(stderr, "wtmux list: %v\n", err)
		return 1
	}
	baseBranch := repo.ResolveBaseBranch(cfg, "")
	wts, err := repo.List(baseBranch)
	if err != nil {
		fmt.Fprintf(stderr, "wtmux list: %v\n", err)
		return 1
	}
	store := state.NewStore(repo.GitCommonDir)
	stFile, err := store.Load()
	if err != nil {
		fmt.Fprintf(stderr, "wtmux list: warning: %v\n", err)
		stFile = &state.File{Branches: map[string]state.Entry{}}
	}

	items := make([]listItemOutput, 0, len(wts))
	for _, wt := range wts {
		name := wt.Branch
		if wt.Detached && name == "" {
			name = "(detached)"
		}
		entry := stFile.Branches[wt.Branch]
		st := entry.Status
		if st == "" {
			st = state.StatusIdle
		}
		updated := ""
		if !entry.UpdatedAt.IsZero() {
			updated = entry.UpdatedAt.UTC().Format(time.RFC3339)
		}
		items = append(items, listItemOutput{
			Branch:            name,
			Path:              wt.Path,
			IsMain:            wt.IsMain,
			Detached:          wt.Detached,
			Exists:            wt.Exists,
			Status:            st,
			Badge:             state.Badge(st),
			Agent:             entry.Agent,
			Note:              entry.Note,
			UpdatedAt:         updated,
			DirtyCount:        wt.DirtyCount,
			Ahead:             wt.Ahead,
			Behind:            wt.Behind,
			LastCommitHash:    wt.LastCommitHash,
			LastCommitSubject: wt.LastCommitSubject,
		})
	}

	if *asJSON {
		return writeJSON(stdout, items)
	}

	useColor := !*noColor && os.Getenv("NO_COLOR") == "" && isTerminalWriter(stdout)
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "BRANCH\tSTATUS\tDIRTY\tAHEAD/BEHIND\tCOMMIT\tNOTE\tUPDATED\tPATH")
	for _, it := range items {
		branchLabel := it.Branch
		if it.IsMain {
			branchLabel += "*"
		}
		badge := colorBadge(it.Badge, it.Status, useColor)
		ab := "-"
		if !it.Detached && it.Branch != baseBranch {
			ab = fmt.Sprintf("+%d/-%d", it.Ahead, it.Behind)
		}
		commit := it.LastCommitHash
		if commit == "" {
			commit = "-"
		}
		note := it.Note
		if note == "" {
			note = "-"
		}
		updated := "-"
		if it.UpdatedAt != "" {
			if t, err := time.Parse(time.RFC3339, it.UpdatedAt); err == nil {
				updated = t.Local().Format("01-02 15:04")
			}
		}
		fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\t%s\t%s\t%s\n",
			branchLabel, badge, it.DirtyCount, ab, commit, note, updated, it.Path)
	}
	_ = tw.Flush()
	return 0
}

func cmdOpen(args []string, stdout, stderr io.Writer, launcher terminal.Launcher) int {
	fs := flag.NewFlagSet("open", flag.ContinueOnError)
	fs.SetOutput(stderr)
	layout := fs.String("layout", "", "terminal layout: tab | split-h | split-v")
	shell := fs.String("shell", "", "shell: powershell | pwsh | cmd")
	command := fs.String("cmd", "", "command/agent to launch")
	printCmd := fs.Bool("print-cmd", false, "print command instead of launching")
	noOpen := fs.Bool("no-open", false, "do not launch terminal")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return 2
	}
	pos := fs.Args()
	if len(pos) < 1 {
		fmt.Fprintln(stderr, "wtmux open: missing required <branch> argument")
		return 2
	}
	target := pos[0]

	repo, err := gitwt.LocateRepo("")
	if err != nil {
		fmt.Fprintf(stderr, "wtmux open: %v\n", err)
		return 1
	}
	cfg, _, err := config.Load(repo.MainRoot)
	if err != nil {
		fmt.Fprintf(stderr, "wtmux open: %v\n", err)
		return 1
	}
	wt, err := repo.FindWorktree(target, cfg.BaseBranch)
	if err != nil {
		fmt.Fprintf(stderr, "wtmux open: %v\n", err)
		return 1
	}

	chosenLayout := cfg.DefaultLayout
	if strings.TrimSpace(*layout) != "" {
		chosenLayout = *layout
	}
	chosenShell := cfg.DefaultShell
	if strings.TrimSpace(*shell) != "" {
		chosenShell = *shell
	}
	chosenCmd := cfg.AgentCommand
	if strings.TrimSpace(*command) != "" {
		chosenCmd = *command
	}

	termRes, err := launcher.Launch(terminal.LaunchRequest{
		Branch:       wt.Branch,
		WorktreePath: wt.Path,
		Layout:       chosenLayout,
		Shell:        chosenShell,
		Command:      chosenCmd,
		PrintOnly:    *printCmd,
		NoOpen:       *noOpen,
	})
	if err != nil {
		fmt.Fprintf(stderr, "wtmux open: %v\n", err)
		return 1
	}
	if *asJSON {
		return writeJSON(stdout, termRes)
	}
	if *printCmd || *noOpen {
		fmt.Fprintln(stdout, termRes.FormattedCmd)
	} else {
		fmt.Fprintf(stdout, "Opened %s (%s): %s\n", wt.Branch, termRes.Backend, termRes.FormattedCmd)
	}
	return 0
}

func cmdStatus(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	agent := fs.String("agent", "", "agent name (e.g. claude, codex, gemini)")
	note := fs.String("note", "", "short status note")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return 2
	}

	pos := fs.Args()
	var branch, st string
	switch len(pos) {
	case 1:
		st = pos[0]
		cur, err := gitwt.CurrentBranch("")
		if err != nil || cur == "" {
			fmt.Fprintln(stderr, "wtmux status: could not detect current branch; pass <branch> <status>")
			return 1
		}
		branch = cur
	case 2:
		branch = pos[0]
		st = pos[1]
	default:
		fmt.Fprintln(stderr, "wtmux status: usage: wtmux status [branch] <idle|running|waiting|done|error> [--agent <name>] [--note <msg>]")
		return 2
	}

	repo, err := gitwt.LocateRepo("")
	if err != nil {
		fmt.Fprintf(stderr, "wtmux status: %v\n", err)
		return 1
	}
	store := state.NewStore(repo.GitCommonDir)
	entry, err := store.Set(branch, st, *agent, *note)
	if err != nil {
		fmt.Fprintf(stderr, "wtmux status: %v\n", err)
		return 1
	}
	if *asJSON {
		return writeJSON(stdout, entry)
	}
	msg := fmt.Sprintf("%s %s", entry.Branch, state.Badge(entry.Status))
	if entry.Agent != "" {
		msg += fmt.Sprintf(" [%s]", entry.Agent)
	}
	if entry.Note != "" {
		msg += fmt.Sprintf(" — %s", entry.Note)
	}
	fmt.Fprintln(stdout, msg)
	return 0
}

func cmdMerge(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("merge", flag.ContinueOnError)
	fs.SetOutput(stderr)
	into := fs.String("into", "", "target base branch")
	squash := fs.Bool("squash", false, "squash merge")
	rebase := fs.Bool("rebase", false, "rebase branch onto target and fast-forward")
	clean := fs.Bool("clean", false, "remove the source worktree after merging")
	deleteBranch := fs.Bool("delete-branch", false, "delete source branch after merging")
	message := fs.String("message", "", "commit message for --squash")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return 2
	}
	pos := fs.Args()
	if len(pos) < 1 {
		fmt.Fprintln(stderr, "wtmux merge: missing required <branch> argument")
		return 2
	}
	branch := pos[0]

	repo, err := gitwt.LocateRepo("")
	if err != nil {
		fmt.Fprintf(stderr, "wtmux merge: %v\n", err)
		return 1
	}
	cfg, _, err := config.Load(repo.MainRoot)
	if err != nil {
		fmt.Fprintf(stderr, "wtmux merge: %v\n", err)
		return 1
	}
	target := repo.ResolveBaseBranch(cfg, *into)

	res, err := repo.Merge(gitwt.MergeOptions{
		Branch:       branch,
		Into:         target,
		Squash:       *squash,
		Rebase:       *rebase,
		Clean:        *clean,
		DeleteBranch: *deleteBranch,
		Message:      *message,
	})
	if err != nil {
		if *asJSON {
			_ = writeJSON(stdout, map[string]any{"error": err.Error(), "result": res})
		} else {
			fmt.Fprintf(stderr, "wtmux merge: %v\n", err)
		}
		return 1
	}

	if res.Cleaned || res.BranchDeleted {
		store := state.NewStore(repo.GitCommonDir)
		_ = store.Delete(branch)
	}

	if *asJSON {
		return writeJSON(stdout, res)
	}
	fmt.Fprintf(stdout, "Merged %s into %s (%s).\n", res.Branch, res.Into, res.Mode)
	if res.Cleaned {
		fmt.Fprintf(stdout, "Removed worktree: %s\n", res.RemovedPath)
	}
	if res.BranchDeleted {
		fmt.Fprintf(stdout, "Deleted branch: %s\n", res.Branch)
	}
	return 0
}

type removeJSONOutput struct {
	*gitwt.RemoveResult
	LockReport *lockcheck.Report `json:"lock_report,omitempty"`
	Error      string            `json:"error,omitempty"`
}

func cmdRemove(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("remove", flag.ContinueOnError)
	fs.SetOutput(stderr)
	force := fs.Bool("force", false, "force remove even with uncommitted changes")
	deleteBranch := fs.Bool("delete-branch", false, "also delete the local branch")
	checkLocks := fs.Bool("check-locks", false, "scan worktree for Windows file locks before/instead of deleting")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return 2
	}
	pos := fs.Args()
	if len(pos) < 1 {
		fmt.Fprintln(stderr, "wtmux remove: missing required <branch> argument")
		return 2
	}
	target := pos[0]

	repo, err := gitwt.LocateRepo("")
	if err != nil {
		fmt.Fprintf(stderr, "wtmux remove: %v\n", err)
		return 1
	}
	cfg, _, err := config.Load(repo.MainRoot)
	if err != nil {
		fmt.Fprintf(stderr, "wtmux remove: %v\n", err)
		return 1
	}

	wt, findErr := repo.FindWorktree(target, cfg.BaseBranch)
	if findErr != nil {
		fmt.Fprintf(stderr, "wtmux remove: %v\n", findErr)
		return 1
	}

	if *checkLocks {
		report, lErr := lockcheck.CheckPath(wt.Path)
		if lErr != nil {
			fmt.Fprintf(stderr, "wtmux remove: lock check failed: %v\n", lErr)
			return 1
		}
		if *asJSON {
			code := writeJSON(stdout, removeJSONOutput{
				RemoveResult: &gitwt.RemoveResult{Branch: wt.Branch, Path: wt.Path, Removed: false},
				LockReport:   report,
			})
			if len(report.Locks) > 0 {
				return 1
			}
			return code
		}
		fmt.Fprintln(stdout, report.Format())
		if len(report.Locks) > 0 {
			return 1
		}
	}

	res, err := repo.Remove(gitwt.RemoveOptions{
		Target:       target,
		Force:        *force,
		DeleteBranch: *deleteBranch,
	})
	if err != nil {
		report, _ := lockcheck.CheckPath(wt.Path)
		if *asJSON {
			_ = writeJSON(stdout, removeJSONOutput{
				RemoveResult: res,
				LockReport:   report,
				Error:        err.Error(),
			})
		} else {
			fmt.Fprintf(stderr, "wtmux remove: %v\n", err)
			if report != nil && len(report.Locks) > 0 {
				fmt.Fprintln(stderr, report.Format())
			}
		}
		return 1
	}

	store := state.NewStore(repo.GitCommonDir)
	if res.Branch != "" {
		_ = store.Delete(res.Branch)
	}

	if *asJSON {
		return writeJSON(stdout, removeJSONOutput{RemoveResult: res})
	}
	fmt.Fprintf(stdout, "Removed worktree %s (%s)\n", res.Branch, res.Path)
	if res.BranchDeleted {
		fmt.Fprintf(stdout, "Deleted branch %s\n", res.Branch)
	}
	return 0
}

type cleanResultOutput struct {
	BaseBranch    string   `json:"base_branch"`
	DryRun        bool     `json:"dry_run"`
	RemovedPaths  []string `json:"removed_paths"`
	PrunedStates  []string `json:"pruned_states"`
	SkippedDirty  []string `json:"skipped_dirty,omitempty"`
}

func cmdClean(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("clean", flag.ContinueOnError)
	fs.SetOutput(stderr)
	mergedOnly := fs.Bool("merged-only", true, "only remove worktrees whose branches are already merged into base")
	dryRun := fs.Bool("dry-run", false, "show what would be removed without deleting")
	yes := fs.Bool("yes", false, "skip confirmation prompt")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return 2
	}

	repo, err := gitwt.LocateRepo("")
	if err != nil {
		fmt.Fprintf(stderr, "wtmux clean: %v\n", err)
		return 1
	}
	cfg, _, err := config.Load(repo.MainRoot)
	if err != nil {
		fmt.Fprintf(stderr, "wtmux clean: %v\n", err)
		return 1
	}
	baseBranch := repo.ResolveBaseBranch(cfg, "")
	wts, err := repo.List(baseBranch)
	if err != nil {
		fmt.Fprintf(stderr, "wtmux clean: %v\n", err)
		return 1
	}

	var candidates []gitwt.WorktreeInfo
	var skippedDirty []string
	activeBranches := make(map[string]bool)
	for _, wt := range wts {
		if wt.Branch != "" {
			activeBranches[wt.Branch] = true
		}
		if wt.IsMain || wt.Detached || wt.Branch == "" || wt.Branch == baseBranch {
			continue
		}
		if *mergedOnly && !repo.IsMerged(wt.Branch, baseBranch) {
			continue
		}
		if wt.DirtyCount > 0 {
			skippedDirty = append(skippedDirty, wt.Branch)
			continue
		}
		candidates = append(candidates, wt)
	}

	store := state.NewStore(repo.GitCommonDir)
	out := cleanResultOutput{
		BaseBranch:   baseBranch,
		DryRun:       *dryRun,
		RemovedPaths: []string{},
		PrunedStates: []string{},
		SkippedDirty: skippedDirty,
	}

	if !*dryRun && !*yes && len(candidates) > 0 && !*asJSON {
		fmt.Fprintf(stdout, "Will remove %d worktree(s). Pass --yes to execute or --dry-run to preview.\n", len(candidates))
		for _, c := range candidates {
			fmt.Fprintf(stdout, "  - %s (%s)\n", c.Branch, c.Path)
		}
		return 0
	}

	for _, c := range candidates {
		if *dryRun {
			out.RemovedPaths = append(out.RemovedPaths, c.Path)
			continue
		}
		if _, err := repo.Remove(gitwt.RemoveOptions{Target: c.Branch, DeleteBranch: true}); err != nil {
			fmt.Fprintf(stderr, "wtmux clean: failed to remove %s: %v\n", c.Branch, err)
			continue
		}
		out.RemovedPaths = append(out.RemovedPaths, c.Path)
		delete(activeBranches, c.Branch)
	}

	if *dryRun {
		stFile, err := store.Load()
		if err == nil {
			for b := range stFile.Branches {
				if !activeBranches[b] {
					out.PrunedStates = append(out.PrunedStates, b)
				}
			}
			sort.Strings(out.PrunedStates)
		}
	} else {
		pruned, _ := store.Prune(activeBranches)
		sort.Strings(pruned)
		out.PrunedStates = pruned
	}

	if *asJSON {
		return writeJSON(stdout, out)
	}
	if *dryRun {
		fmt.Fprintf(stdout, "Dry run (base=%s): %d worktree(s) would be removed, %d stale state(s) would be pruned.\n",
			out.BaseBranch, len(out.RemovedPaths), len(out.PrunedStates))
	} else {
		fmt.Fprintf(stdout, "Cleaned %d worktree(s), pruned %d stale state(s).\n",
			len(out.RemovedPaths), len(out.PrunedStates))
	}
	for _, p := range out.RemovedPaths {
		fmt.Fprintf(stdout, "  - %s\n", p)
	}
	if len(out.SkippedDirty) > 0 {
		fmt.Fprintf(stdout, "Skipped dirty worktree(s): %s\n", strings.Join(out.SkippedDirty, ", "))
	}
	return 0
}

func cmdDoctor(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	checkLocks := fs.Bool("check-locks", false, "scan linked worktrees for Windows file locks")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return 2
	}

	gitPath, gitErr := exec.LookPath("git")
	wtPath, wtErr := exec.LookPath("wt.exe")
	repo, repoErr := gitwt.LocateRepo("")

	info := map[string]any{
		"git_found": gitErr == nil,
		"git_path":  gitPath,
		"wt_found":  wtErr == nil,
		"wt_path":   wtPath,
		"in_repo":   repoErr == nil,
	}

	var lockReports []*lockcheck.Report
	if repoErr == nil {
		cfg, cfgExists, cfgErr := config.Load(repo.MainRoot)
		info["repo_main_root"] = repo.MainRoot
		info["git_common_dir"] = repo.GitCommonDir
		info["config_exists"] = cfgExists
		if cfgErr != nil {
			info["config_error"] = cfgErr.Error()
		} else {
			info["base_branch"] = cfg.BaseBranch
		}
		if *checkLocks {
			if wts, err := repo.List(cfg.BaseBranch); err == nil {
				for _, wt := range wts {
					if wt.IsMain || !wt.Exists {
						continue
					}
					if rep, rErr := lockcheck.CheckPath(wt.Path); rErr == nil {
						lockReports = append(lockReports, rep)
					}
				}
			}
			info["lock_reports"] = lockReports
		}
	}

	if *asJSON {
		return writeJSON(stdout, info)
	}

	fmt.Fprintf(stdout, "git:    %s\n", okOrMissing(gitErr == nil, gitPath))
	fmt.Fprintf(stdout, "wt.exe: %s\n", okOrMissing(wtErr == nil, wtPath+" (fallback enabled if missing)"))
	if repoErr != nil {
		fmt.Fprintf(stdout, "repo:   not inside a git repository\n")
	} else {
		fmt.Fprintf(stdout, "repo:   %s\n", repo.MainRoot)
		fmt.Fprintf(stdout, "common: %s\n", repo.GitCommonDir)
		for _, rep := range lockReports {
			fmt.Fprintln(stdout, rep.Format())
		}
	}
	return 0
}

func cmdHookSnippet(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("hook-snippet", flag.ContinueOnError)
	fs.SetOutput(stderr)
	agent := fs.String("agent", "generic", "target agent: claude | codex | generic")
	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return 2
	}

	switch strings.ToLower(strings.TrimSpace(*agent)) {
	case "claude":
		fmt.Fprintln(stdout, `# Claude Code hooks snippet (~/.claude/settings.json)
{
  "hooks": {
    "UserPromptSubmit": [
      { "type": "command", "command": "wtmux status running --agent claude --note \"working\"" }
    ],
    "Notification": [
      { "type": "command", "command": "wtmux status waiting --agent claude --note \"needs input\"" }
    ],
    "Stop": [
      { "type": "command", "command": "wtmux status done --agent claude --note \"finished\"" }
    ]
  }
}`)
	case "codex":
		fmt.Fprintln(stdout, `# Codex CLI wrapper / hook snippet
wtmux status running --agent codex --note "executing task"
codex
wtmux status waiting --agent codex --note "ready for review"`)
	default:
		fmt.Fprintln(stdout, `# Generic AI coding agent / PowerShell hook snippet
wtmux status running --agent generic --note "started"
# ... run your agent ...
wtmux status waiting --agent generic --note "awaiting review"
# When finished:
wtmux status done --agent generic --note "completed"`)
	}
	return 0
}

func okOrMissing(ok bool, detail string) string {
	if ok {
		return "OK (" + detail + ")"
	}
	return "MISSING"
}

func writeJSON(w io.Writer, v any) int {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return 1
	}
	return 0
}

func colorBadge(badge, status string, useColor bool) string {
	if !useColor {
		return badge
	}
	switch status {
	case state.StatusRunning:
		return "\x1b[36m" + badge + "\x1b[0m"
	case state.StatusWaiting:
		return "\x1b[33m" + badge + "\x1b[0m"
	case state.StatusDone:
		return "\x1b[32m" + badge + "\x1b[0m"
	case state.StatusError:
		return "\x1b[31m" + badge + "\x1b[0m"
	default:
		return "\x1b[90m" + badge + "\x1b[0m"
	}
}

func isTerminalWriter(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return (info.Mode() & os.ModeCharDevice) != 0
}

// reorderArgs moves flags before positional arguments so users can run
// e.g. `wtmux add feat/auth --no-open` as well as `wtmux add --no-open feat/auth`.
func reorderArgs(fs *flag.FlagSet, args []string) []string {
	var flags, positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			flags = append(flags, a)
			if !strings.Contains(a, "=") {
				name := strings.TrimLeft(a, "-")
				if f := fs.Lookup(name); f != nil {
					if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); !ok || !bf.IsBoolFlag() {
						if i+1 < len(args) {
							i++
							flags = append(flags, args[i])
						}
					}
				}
			}
			continue
		}
		positional = append(positional, a)
	}
	return append(flags, positional...)
}

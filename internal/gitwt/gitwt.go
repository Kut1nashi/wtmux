package gitwt

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"github.com/Kut1nashi/wtmux/internal/config"
)

// Repo describes a Git repository resolved from either the main checkout or any linked worktree.
type Repo struct {
	MainRoot     string `json:"main_root"`
	CurrentRoot  string `json:"current_root"`
	GitCommonDir string `json:"git_common_dir"`
	Name         string `json:"name"`
}

// WorktreeInfo contains metadata and live Git stats for a single worktree.
type WorktreeInfo struct {
	Path              string `json:"path"`
	Head              string `json:"head"`
	Branch            string `json:"branch"`
	Detached          bool   `json:"detached"`
	IsMain            bool   `json:"is_main"`
	Exists            bool   `json:"exists"`
	DirtyCount        int    `json:"dirty_count"`
	Ahead             int    `json:"ahead"`
	Behind            int    `json:"behind"`
	LastCommitHash    string `json:"last_commit_hash,omitempty"`
	LastCommitSubject string `json:"last_commit_subject,omitempty"`
}

// AddOptions configures creating or attaching a worktree.
type AddOptions struct {
	Branch        string
	BaseRef       string
	WorktreeRoot  string
	CopyFiles     []string
	SetupCommands []string
	NoCopy        bool
	NoSetup       bool
}

// AddResult summarizes what Add performed.
type AddResult struct {
	Branch        string   `json:"branch"`
	BaseRef       string   `json:"base_ref,omitempty"`
	Path          string   `json:"path"`
	CreatedBranch bool     `json:"created_branch"`
	CopiedFiles   []string `json:"copied_files,omitempty"`
	SkippedFiles  []string `json:"skipped_files,omitempty"`
	SetupRan      []string `json:"setup_ran,omitempty"`
}

// MergeOptions configures merging a feature branch back into a base branch.
type MergeOptions struct {
	Branch       string
	Into         string
	Squash       bool
	Rebase       bool
	Clean        bool
	DeleteBranch bool
	Message      string
}

// MergeResult summarizes the merge outcome.
type MergeResult struct {
	Branch         string   `json:"branch"`
	Into           string   `json:"into"`
	Mode           string   `json:"mode"` // merge | squash | rebase
	CommitCreated  bool     `json:"commit_created"`
	ConflictFiles  []string `json:"conflict_files,omitempty"`
	Cleaned        bool     `json:"cleaned"`
	BranchDeleted  bool     `json:"branch_deleted"`
	RemovedPath    string   `json:"removed_path,omitempty"`
	TargetWorktree string   `json:"target_worktree,omitempty"`
}

// RemoveOptions configures removing a worktree.
type RemoveOptions struct {
	Target       string // branch name or path
	Force        bool
	DeleteBranch bool
}

// RemoveResult summarizes a remove operation.
type RemoveResult struct {
	Branch        string `json:"branch"`
	Path          string `json:"path"`
	Removed       bool   `json:"removed"`
	BranchDeleted bool   `json:"branch_deleted"`
}

// LocateRepo locates the main repo root and shared .git common-dir from startDir (or cwd if empty).
func LocateRepo(startDir string) (*Repo, error) {
	if startDir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return nil, fmt.Errorf("get working directory: %w", err)
		}
		startDir = wd
	}

	top, err := runGit(startDir, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, fmt.Errorf("not inside a git repository: %w", err)
	}
	currentRoot, err := filepath.Abs(strings.TrimSpace(top))
	if err != nil {
		return nil, err
	}

	commonRaw, err := runGit(startDir, "rev-parse", "--git-common-dir")
	if err != nil {
		return nil, fmt.Errorf("resolve git common dir: %w", err)
	}
	commonDir := strings.TrimSpace(commonRaw)
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(startDir, commonDir)
	}
	commonDir, err = filepath.Abs(commonDir)
	if err != nil {
		return nil, err
	}

	// The first entry of `git worktree list --porcelain` is always the main worktree.
	mainRoot := currentRoot
	if listOut, lErr := runGit(currentRoot, "worktree", "list", "--porcelain"); lErr == nil {
		entries := ParsePorcelainList(listOut)
		if len(entries) > 0 && entries[0].Path != "" {
			if abs, aErr := filepath.Abs(entries[0].Path); aErr == nil {
				mainRoot = abs
			}
		}
	}

	return &Repo{
		MainRoot:     filepath.Clean(mainRoot),
		CurrentRoot:  filepath.Clean(currentRoot),
		GitCommonDir: filepath.Clean(commonDir),
		Name:         filepath.Base(mainRoot),
	}, nil
}

// SanitizeBranch maps a Git branch name to a safe single directory segment on Windows.
// Slashes such as "feat/auth-v2" become "feat--auth-v2".
func SanitizeBranch(branch string) string {
	s := strings.TrimSpace(branch)
	replacer := strings.NewReplacer(
		"/", "--",
		`\`, "--",
		":", "-",
		"*", "-",
		"?", "-",
		`"`, "-",
		"<", "-",
		">", "-",
		"|", "-",
	)
	s = replacer.Replace(s)
	s = strings.Trim(s, ". ")
	if s == "" {
		return "branch"
	}
	return s
}

// WorktreePath computes the canonical worktree path for a branch.
func (r *Repo) WorktreePath(branch, customRoot string) string {
	safe := SanitizeBranch(branch)
	customRoot = strings.TrimSpace(customRoot)
	if customRoot != "" {
		if !filepath.IsAbs(customRoot) {
			customRoot = filepath.Join(r.MainRoot, customRoot)
		}
		return filepath.Clean(filepath.Join(customRoot, safe))
	}
	return filepath.Clean(filepath.Join(filepath.Dir(r.MainRoot), ".wtmux-worktrees", r.Name, safe))
}

// CurrentBranch returns the checked-out branch name at dir, or empty string if detached.
func CurrentBranch(dir string) (string, error) {
	out, err := runGit(dir, "branch", "--show-current")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// BranchExists reports whether refs/heads/<branch> exists locally.
func (r *Repo) BranchExists(branch string) bool {
	_, err := runGit(r.MainRoot, "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	return err == nil
}

// ResolveBaseBranch picks the best default base branch.
func (r *Repo) ResolveBaseBranch(cfg config.Config, explicit string) string {
	if s := strings.TrimSpace(explicit); s != "" {
		return s
	}
	if s := strings.TrimSpace(cfg.BaseBranch); s != "" && r.BranchExists(s) {
		return s
	}
	for _, candidate := range []string{"main", "master"} {
		if r.BranchExists(candidate) {
			return candidate
		}
	}
	if cur, err := CurrentBranch(r.MainRoot); err == nil && cur != "" {
		return cur
	}
	return cfg.BaseBranch
}

// Add creates a new worktree (creating the branch from BaseRef if it does not exist),
// copies configured gitignored files, and runs setup_commands.
func (r *Repo) Add(opts AddOptions) (*AddResult, error) {
	branch := strings.TrimSpace(opts.Branch)
	if branch == "" {
		return nil, errors.New("branch name cannot be empty")
	}

	wtPath := r.WorktreePath(branch, opts.WorktreeRoot)
	if err := os.MkdirAll(filepath.Dir(wtPath), 0o755); err != nil {
		return nil, fmt.Errorf("create worktree parent dir: %w", err)
	}

	exists := r.BranchExists(branch)
	var gitArgs []string
	res := &AddResult{
		Branch:        branch,
		Path:          wtPath,
		CreatedBranch: !exists,
	}

	if exists {
		gitArgs = []string{"worktree", "add", wtPath, branch}
	} else {
		base := strings.TrimSpace(opts.BaseRef)
		if base == "" {
			base = "HEAD"
		}
		res.BaseRef = base
		gitArgs = []string{"worktree", "add", "-b", branch, wtPath, base}
	}

	if _, err := runGit(r.MainRoot, gitArgs...); err != nil {
		return nil, fmt.Errorf("git %s failed: %w", strings.Join(gitArgs, " "), err)
	}

	if !opts.NoCopy && len(opts.CopyFiles) > 0 {
		copied, skipped, err := CopyIgnoredFiles(r.MainRoot, wtPath, opts.CopyFiles)
		if err != nil {
			return res, fmt.Errorf("copy_files failed: %w", err)
		}
		res.CopiedFiles = copied
		res.SkippedFiles = skipped
	}

	if !opts.NoSetup && len(opts.SetupCommands) > 0 {
		ran, err := RunSetupCommands(wtPath, opts.SetupCommands)
		if err != nil {
			res.SetupRan = ran
			return res, fmt.Errorf("setup_commands failed: %w", err)
		}
		res.SetupRan = ran
	}

	return res, nil
}

// List parses `git worktree list --porcelain` and concurrently computes status metrics for each worktree.
func (r *Repo) List(baseBranch string) ([]WorktreeInfo, error) {
	out, err := runGit(r.MainRoot, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, fmt.Errorf("git worktree list failed: %w", err)
	}
	items := ParsePorcelainList(out)
	if len(items) == 0 {
		return items, nil
	}

	baseExists := baseBranch != "" && r.BranchExists(baseBranch)
	var wg sync.WaitGroup
	for i := range items {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			item := &items[idx]
			item.Path = filepath.Clean(item.Path)
			item.IsMain = pathsEqual(item.Path, r.MainRoot)
			if st, statErr := os.Stat(item.Path); statErr == nil && st.IsDir() {
				item.Exists = true
			}
			if !item.Exists {
				return
			}

			if dirtyOut, dErr := runGit(item.Path, "status", "--porcelain"); dErr == nil {
				item.DirtyCount = countNonEmptyLines(dirtyOut)
			}

			if logOut, lErr := runGit(item.Path, "log", "-1", "--format=%h%x00%s"); lErr == nil {
				logOut = strings.TrimSpace(logOut)
				if parts := strings.SplitN(logOut, "\x00", 2); len(parts) == 2 {
					item.LastCommitHash = parts[0]
					item.LastCommitSubject = parts[1]
				} else if logOut != "" {
					item.LastCommitHash = logOut
				}
			}

			if baseExists && !item.Detached && item.Branch != "" && item.Branch != baseBranch {
				if abOut, abErr := runGit(item.Path, "rev-list", "--left-right", "--count", baseBranch+"...HEAD"); abErr == nil {
					fields := strings.Fields(abOut)
					if len(fields) == 2 {
						item.Behind, _ = strconv.Atoi(fields[0])
						item.Ahead, _ = strconv.Atoi(fields[1])
					}
				}
			}
		}(i)
	}
	wg.Wait()
	return items, nil
}

// FindWorktree finds a worktree matching branch name or path.
func (r *Repo) FindWorktree(target string, baseBranch string) (*WorktreeInfo, error) {
	items, err := r.List(baseBranch)
	if err != nil {
		return nil, err
	}
	target = strings.TrimSpace(target)
	targetAbs, _ := filepath.Abs(target)
	for i := range items {
		if items[i].Branch == target {
			return &items[i], nil
		}
		if pathsEqual(items[i].Path, targetAbs) || pathsEqual(items[i].Path, target) {
			return &items[i], nil
		}
	}
	return nil, fmt.Errorf("worktree for %q not found", target)
}

// IsMerged reports whether branch is an ancestor of baseBranch.
func (r *Repo) IsMerged(branch, baseBranch string) bool {
	if branch == "" || baseBranch == "" || branch == baseBranch {
		return false
	}
	_, err := runGit(r.MainRoot, "merge-base", "--is-ancestor", branch, baseBranch)
	return err == nil
}

// Merge merges branch into opts.Into using merge, squash, or rebase.
func (r *Repo) Merge(opts MergeOptions) (*MergeResult, error) {
	branch := strings.TrimSpace(opts.Branch)
	into := strings.TrimSpace(opts.Into)
	if branch == "" {
		return nil, errors.New("branch name cannot be empty")
	}
	if into == "" {
		return nil, errors.New("target base branch (--into) cannot be empty")
	}
	if branch == into {
		return nil, fmt.Errorf("cannot merge branch %q into itself", branch)
	}

	mode := "merge"
	if opts.Squash {
		mode = "squash"
	} else if opts.Rebase {
		mode = "rebase"
	}

	res := &MergeResult{
		Branch: branch,
		Into:   into,
		Mode:   mode,
	}

	// Find worktree that has `into` checked out, otherwise use MainRoot.
	targetWT := r.MainRoot
	items, err := r.List(into)
	if err != nil {
		return res, err
	}
	var srcWT *WorktreeInfo
	for i := range items {
		if items[i].Branch == into {
			targetWT = items[i].Path
		}
		if items[i].Branch == branch {
			srcWT = &items[i]
		}
	}
	res.TargetWorktree = targetWT

	// Ensure target worktree is clean before touching branches.
	if dirtyOut, err := runGit(targetWT, "status", "--porcelain"); err == nil && countNonEmptyLines(dirtyOut) > 0 {
		return res, fmt.Errorf("target worktree %s has uncommitted changes; commit or stash them before merging", targetWT)
	}

	curTargetBranch, _ := CurrentBranch(targetWT)
	if curTargetBranch != into {
		if _, err := runGit(targetWT, "checkout", into); err != nil {
			return res, fmt.Errorf("checkout %q in %s failed: %w", into, targetWT, err)
		}
	}

	switch mode {
	case "squash":
		if _, err := runGit(targetWT, "merge", "--squash", branch); err != nil {
			res.ConflictFiles = listConflictFiles(targetWT)
			return res, formatMergeError("squash merge", branch, into, res.ConflictFiles, err)
		}
		// Check if anything is staged to commit.
		if _, diffErr := runGit(targetWT, "diff", "--cached", "--quiet"); diffErr != nil {
			msg := strings.TrimSpace(opts.Message)
			if msg == "" {
				msg = fmt.Sprintf("feat: squash merge %s", branch)
			}
			if _, cErr := runGit(targetWT, "commit", "-m", msg); cErr != nil {
				return res, fmt.Errorf("commit squash merge failed: %w", cErr)
			}
			res.CommitCreated = true
		}
	case "rebase":
		if srcWT == nil {
			return res, fmt.Errorf("rebase mode requires branch %q to be checked out in a worktree", branch)
		}
		if _, err := runGit(srcWT.Path, "rebase", into); err != nil {
			res.ConflictFiles = listConflictFiles(srcWT.Path)
			return res, formatMergeError("rebase", branch, into, res.ConflictFiles, err)
		}
		if _, err := runGit(targetWT, "merge", "--ff-only", branch); err != nil {
			return res, fmt.Errorf("fast-forward %s onto rebased %s failed: %w", into, branch, err)
		}
		res.CommitCreated = true
	default:
		if _, err := runGit(targetWT, "merge", "--no-ff", "--no-edit", branch); err != nil {
			res.ConflictFiles = listConflictFiles(targetWT)
			return res, formatMergeError("merge", branch, into, res.ConflictFiles, err)
		}
		res.CommitCreated = true
	}

	if opts.Clean && srcWT != nil && !srcWT.IsMain {
		remRes, remErr := r.Remove(RemoveOptions{
			Target:       branch,
			Force:        false,
			DeleteBranch: false,
		})
		if remErr != nil {
			return res, fmt.Errorf("merged successfully, but failed to remove worktree %s: %w", srcWT.Path, remErr)
		}
		res.Cleaned = remRes.Removed
		res.RemovedPath = remRes.Path
	}

	if opts.DeleteBranch {
		delFlag := "-d"
		if mode == "squash" {
			// Squash commits do not preserve parent ancestry, so git branch -d refuses.
			delFlag = "-D"
		}
		if _, err := runGit(targetWT, "branch", delFlag, branch); err != nil {
			return res, fmt.Errorf("merged successfully, but failed to delete branch %q: %w", branch, err)
		}
		res.BranchDeleted = true
	}

	return res, nil
}

// Remove deletes a linked worktree and optionally deletes its branch.
func (r *Repo) Remove(opts RemoveOptions) (*RemoveResult, error) {
	wt, err := r.FindWorktree(opts.Target, "")
	if err != nil {
		return nil, err
	}
	if wt.IsMain {
		return nil, fmt.Errorf("refusing to remove main repository worktree %s", wt.Path)
	}

	res := &RemoveResult{
		Branch: wt.Branch,
		Path:   wt.Path,
	}

	args := []string{"worktree", "remove"}
	if opts.Force {
		args = append(args, "--force")
	}
	args = append(args, wt.Path)

	if _, err := runGit(r.MainRoot, args...); err != nil {
		return res, fmt.Errorf("git worktree remove failed for %s: %w", wt.Path, err)
	}
	res.Removed = true

	if opts.DeleteBranch && wt.Branch != "" && !wt.Detached {
		flag := "-d"
		if opts.Force {
			flag = "-D"
		}
		if _, err := runGit(r.MainRoot, "branch", flag, wt.Branch); err != nil {
			return res, fmt.Errorf("worktree removed, but failed to delete branch %q: %w", wt.Branch, err)
		}
		res.BranchDeleted = true
	}

	return res, nil
}

// ParsePorcelainList parses `git worktree list --porcelain` output.
func ParsePorcelainList(output string) []WorktreeInfo {
	var result []WorktreeInfo
	var cur *WorktreeInfo

	flush := func() {
		if cur != nil && cur.Path != "" {
			result = append(result, *cur)
		}
		cur = nil
	}

	lines := strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n")
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			flush()
			continue
		}
		if strings.HasPrefix(line, "worktree ") {
			flush()
			cur = &WorktreeInfo{Path: strings.TrimPrefix(line, "worktree ")}
			continue
		}
		if cur == nil {
			continue
		}
		switch {
		case strings.HasPrefix(line, "HEAD "):
			cur.Head = strings.TrimPrefix(line, "HEAD ")
		case strings.HasPrefix(line, "branch "):
			ref := strings.TrimPrefix(line, "branch ")
			cur.Branch = strings.TrimPrefix(ref, "refs/heads/")
		case line == "detached":
			cur.Detached = true
		}
	}
	flush()
	return result
}

// CopyIgnoredFiles copies relative file paths from srcRoot to dstRoot, preserving subdirectories.
// Missing source files are recorded in skipped without failing.
func CopyIgnoredFiles(srcRoot, dstRoot string, files []string) (copied, skipped []string, err error) {
	for _, rel := range files {
		rel = strings.TrimSpace(rel)
		if rel == "" {
			continue
		}
		cleanRel := filepath.FromSlash(rel)
		src := filepath.Join(srcRoot, cleanRel)
		info, statErr := os.Stat(src)
		if statErr != nil || info.IsDir() {
			skipped = append(skipped, rel)
			continue
		}
		dst := filepath.Join(dstRoot, cleanRel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return copied, skipped, fmt.Errorf("create dir for %s: %w", rel, err)
		}
		if err := copyFile(src, dst, info.Mode()); err != nil {
			return copied, skipped, fmt.Errorf("copy %s: %w", rel, err)
		}
		copied = append(copied, rel)
	}
	return copied, skipped, nil
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode.Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// RunSetupCommands executes shell setup commands sequentially inside worktreePath.
func RunSetupCommands(worktreePath string, commands []string) ([]string, error) {
	var ran []string
	for _, rawCmd := range commands {
		cmdStr := strings.TrimSpace(rawCmd)
		if cmdStr == "" {
			continue
		}
		var cmd *exec.Cmd
		if runtime.GOOS == "windows" {
			cmd = exec.Command("cmd.exe", "/C", cmdStr)
		} else {
			cmd = exec.Command("sh", "-c", cmdStr)
		}
		cmd.Dir = worktreePath
		out, err := cmd.CombinedOutput()
		if err != nil {
			return ran, fmt.Errorf("command %q failed: %w\n%s", cmdStr, err, strings.TrimSpace(string(out)))
		}
		ran = append(ran, cmdStr)
	}
	return ran, nil
}

func listConflictFiles(dir string) []string {
	out, err := runGit(dir, "diff", "--name-only", "--diff-filter=U")
	if err != nil {
		return nil
	}
	var files []string
	for _, line := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
		if s := strings.TrimSpace(line); s != "" {
			files = append(files, s)
		}
	}
	return files
}

func formatMergeError(op, branch, into string, conflicts []string, err error) error {
	if len(conflicts) > 0 {
		return fmt.Errorf("%s conflict while merging %q into %q.\nConflicted files:\n  - %s\nResolve conflicts manually, or run `git merge --abort` to cancel.",
			op, branch, into, strings.Join(conflicts, "\n  - "))
	}
	return fmt.Errorf("%s %q into %q failed: %w", op, branch, into, err)
}

func runGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		errMsg := strings.TrimSpace(stderr.String())
		if errMsg == "" {
			errMsg = strings.TrimSpace(stdout.String())
		}
		if errMsg != "" {
			return stdout.String(), fmt.Errorf("%w: %s", err, errMsg)
		}
		return stdout.String(), err
	}
	return stdout.String(), nil
}

func countNonEmptyLines(s string) int {
	n := 0
	for _, line := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) != "" {
			n++
		}
	}
	return n
}

func pathsEqual(a, b string) bool {
	ca := filepath.Clean(a)
	cb := filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

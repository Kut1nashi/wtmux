package cli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Kut1nashi/wtmux/internal/terminal"
)

type mockLauncher struct {
	requests []terminal.LaunchRequest
}

func (m *mockLauncher) Launch(req terminal.LaunchRequest) (*terminal.LaunchResult, error) {
	m.requests = append(m.requests, req)
	args, err := terminal.BuildWTArgs(req)
	if err != nil {
		return nil, err
	}
	return &terminal.LaunchResult{
		Backend:      "mock",
		Executable:   "wt.exe",
		Args:         args,
		FormattedCmd: terminal.FormatCommand("wt.exe", args),
		Launched:     !req.NoOpen && !req.PrintOnly,
	}, nil
}

// Helper subprocess used by TestCLIRemoveDetectsLockedWorktreeFile.
func TestCLILockHelper(t *testing.T) {
	if os.Getenv("WTMUX_CLI_LOCK_HELPER") != "1" {
		return
	}
	target := os.Getenv("WTMUX_CLI_LOCK_FILE")
	f, err := os.OpenFile(target, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		fmt.Fprintf(os.Stderr, "open failed: %v\n", err)
		os.Exit(2)
	}
	defer f.Close()
	fmt.Println("READY")
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
}

func initTempRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	repoDir := filepath.Join(root, "demo-app")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	runGitTest(t, repoDir, "init", "-b", "main")
	runGitTest(t, repoDir, "config", "user.name", "wtmux-test")
	runGitTest(t, repoDir, "config", "user.email", "test@wtmux.local")

	mustWrite(t, filepath.Join(repoDir, ".gitignore"), ".env\nconfig/local.json\nsetup.ok\n")
	mustWrite(t, filepath.Join(repoDir, "README.md"), "# demo\n")
	mustWrite(t, filepath.Join(repoDir, ".env"), "API_KEY=secret\n")
	mustWrite(t, filepath.Join(repoDir, "config", "local.json"), `{"debug":true}`+"\n")

	runGitTest(t, repoDir, "add", ".gitignore", "README.md")
	runGitTest(t, repoDir, "commit", "-m", "initial commit")
	return repoDir
}

func runGitTest(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir for %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func withChdir(t *testing.T, dir string, fn func()) {
	t.Helper()
	prev, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("chdir %s: %v", dir, err)
	}
	defer func() { _ = os.Chdir(prev) }()
	fn()
}

func TestEndToEndParallelWorkflowAndSquashMerge(t *testing.T) {
	repoDir := initTempRepo(t)
	launcher := &mockLauncher{}

	var alphaPath, betaPath string

	withChdir(t, repoDir, func() {
		// 1. init creates .wtmux.toml
		var out, errBuf bytes.Buffer
		if code := ExecuteWithLauncher([]string{"init"}, &out, &errBuf, launcher); code != 0 {
			t.Fatalf("init failed (%d): %s", code, errBuf.String())
		}

		// Configure copy_files including nested path and setup_commands.
		setupCmd := "echo ok> setup.ok"
		if runtime.GOOS != "windows" {
			setupCmd = "echo ok > setup.ok"
		}
		toml := fmt.Sprintf(`base_branch = "main"
copy_files = [".env", "config/local.json"]
setup_commands = [%q]
default_shell = "powershell"
default_layout = "tab"
`, setupCmd)
		mustWrite(t, filepath.Join(repoDir, ".wtmux.toml"), toml)
		runGitTest(t, repoDir, "add", ".wtmux.toml")
		runGitTest(t, repoDir, "commit", "-m", "chore: add .wtmux.toml")

		// 2. Parallel add of feat/alpha and fix/beta.
		out.Reset()
		errBuf.Reset()
		if code := ExecuteWithLauncher([]string{"add", "feat/alpha", "--no-open", "--json"}, &out, &errBuf, launcher); code != 0 {
			t.Fatalf("add feat/alpha failed (%d): %s", code, errBuf.String())
		}
		var alphaRes addJSONOutput
		if err := json.Unmarshal(out.Bytes(), &alphaRes); err != nil {
			t.Fatalf("unmarshal add alpha: %v\n%s", err, out.String())
		}
		alphaPath = alphaRes.Path
		if !strings.HasSuffix(alphaPath, "feat--alpha") {
			t.Errorf("expected sanitized path ending with feat--alpha, got %s", alphaPath)
		}
		if _, err := os.Stat(filepath.Join(alphaPath, ".env")); err != nil {
			t.Errorf(".env not copied to alpha: %v", err)
		}
		if _, err := os.Stat(filepath.Join(alphaPath, "config", "local.json")); err != nil {
			t.Errorf("config/local.json not copied to alpha: %v", err)
		}
		if _, err := os.Stat(filepath.Join(alphaPath, "setup.ok")); err != nil {
			t.Errorf("setup_commands did not run in alpha: %v", err)
		}

		out.Reset()
		errBuf.Reset()
		if code := ExecuteWithLauncher([]string{"add", "fix/beta", "--no-open", "--json"}, &out, &errBuf, launcher); code != 0 {
			t.Fatalf("add fix/beta failed (%d): %s", code, errBuf.String())
		}
		var betaRes addJSONOutput
		if err := json.Unmarshal(out.Bytes(), &betaRes); err != nil {
			t.Fatalf("unmarshal add beta: %v\n%s", err, out.String())
		}
		betaPath = betaRes.Path
		if !strings.HasSuffix(betaPath, "fix--beta") {
			t.Errorf("expected sanitized path ending with fix--beta, got %s", betaPath)
		}
	})

	// 3. Make a commit inside feat/alpha and test status auto-detection from inside the sub-worktree.
	mustWrite(t, filepath.Join(alphaPath, "feature.txt"), "new alpha feature\n")
	runGitTest(t, alphaPath, "add", "feature.txt")
	runGitTest(t, alphaPath, "commit", "-m", "feat: add alpha feature")

	// Make fix/beta dirty.
	mustWrite(t, filepath.Join(betaPath, "wip.txt"), "uncommitted change\n")

	withChdir(t, alphaPath, func() {
		var out, errBuf bytes.Buffer
		if code := ExecuteWithLauncher([]string{"status", "waiting", "--agent", "claude", "--note", "ready for review"}, &out, &errBuf, launcher); code != 0 {
			t.Fatalf("status auto-detect failed (%d): %s", code, errBuf.String())
		}
	})

	// Verify list --json from main repo reflects ahead/behind, dirty count, and status badge.
	withChdir(t, repoDir, func() {
		var out, errBuf bytes.Buffer
		if code := ExecuteWithLauncher([]string{"list", "--json"}, &out, &errBuf, launcher); code != 0 {
			t.Fatalf("list --json failed (%d): %s", code, errBuf.String())
		}
		var items []listItemOutput
		if err := json.Unmarshal(out.Bytes(), &items); err != nil {
			t.Fatalf("unmarshal list: %v\n%s", err, out.String())
		}
		foundAlpha := false
		foundBeta := false
		for _, it := range items {
			if it.Branch == "feat/alpha" {
				foundAlpha = true
				if it.Badge != "[WAITING]" || it.Agent != "claude" || it.Ahead != 1 {
					t.Errorf("unexpected alpha list item: %+v", it)
				}
			}
			if it.Branch == "fix/beta" {
				foundBeta = true
				if it.DirtyCount != 1 {
					t.Errorf("expected beta DirtyCount=1, got %+v", it)
				}
			}
		}
		if !foundAlpha || !foundBeta {
			t.Fatalf("missing branches in list output: %+v", items)
		}

		// 4. Squash merge feat/alpha into main with --clean --delete-branch.
		out.Reset()
		errBuf.Reset()
		if code := ExecuteWithLauncher([]string{"merge", "feat/alpha", "--squash", "--clean", "--delete-branch", "--json"}, &out, &errBuf, launcher); code != 0 {
			t.Fatalf("merge squash failed (%d): %s\n%s", code, errBuf.String(), out.String())
		}
		if _, err := os.Stat(filepath.Join(repoDir, "feature.txt")); err != nil {
			t.Errorf("feature.txt missing on main after squash merge: %v", err)
		}
		if _, err := os.Stat(alphaPath); !os.IsNotExist(err) {
			t.Errorf("expected alpha worktree dir %s to be removed", alphaPath)
		}
		// Clean up dirty beta worktree with --force --delete-branch.
		out.Reset()
		errBuf.Reset()
		if code := ExecuteWithLauncher([]string{"remove", "fix/beta", "--force", "--delete-branch"}, &out, &errBuf, launcher); code != 0 {
			t.Fatalf("remove fix/beta failed (%d): %s", code, errBuf.String())
		}
	})
}

func TestCLIRemoveDetectsLockedWorktreeFile(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows Restart Manager lock test")
	}
	repoDir := initTempRepo(t)
	launcher := &mockLauncher{}
	var wtPath string

	withChdir(t, repoDir, func() {
		var out, errBuf bytes.Buffer
		if code := ExecuteWithLauncher([]string{"add", "feat/locked", "--no-open", "--json"}, &out, &errBuf, launcher); code != 0 {
			t.Fatalf("add failed (%d): %s", code, errBuf.String())
		}
		var res addJSONOutput
		if err := json.Unmarshal(out.Bytes(), &res); err != nil {
			t.Fatalf("unmarshal add: %v", err)
		}
		wtPath = res.Path
	})

	lockedFile := filepath.Join(wtPath, "README.md")
	helper := exec.Command(os.Args[0], "-test.run=TestCLILockHelper")
	helper.Env = append(os.Environ(), "WTMUX_CLI_LOCK_HELPER=1", "WTMUX_CLI_LOCK_FILE="+lockedFile)
	stdin, err := helper.StdinPipe()
	if err != nil {
		t.Fatalf("StdinPipe: %v", err)
	}
	stdout, err := helper.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe: %v", err)
	}
	if err := helper.Start(); err != nil {
		t.Fatalf("start helper: %v", err)
	}
	helperPID := uint32(helper.Process.Pid)

	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || !strings.Contains(line, "READY") {
		_ = helper.Process.Kill()
		t.Fatalf("helper not ready: %q err=%v", line, err)
	}

	withChdir(t, repoDir, func() {
		var out, errBuf bytes.Buffer
		code := ExecuteWithLauncher([]string{"remove", "feat/locked", "--check-locks", "--json"}, &out, &errBuf, launcher)
		if code == 0 {
			_ = stdin.Close()
			_ = helper.Wait()
			t.Fatalf("expected non-zero exit when file is locked; out=%s", out.String())
		}
		var remOut removeJSONOutput
		if err := json.Unmarshal(out.Bytes(), &remOut); err != nil {
			_ = stdin.Close()
			_ = helper.Wait()
			t.Fatalf("unmarshal remove lock report: %v\n%s", err, out.String())
		}
		found := false
		if remOut.LockReport != nil {
			for _, l := range remOut.LockReport.Locks {
				if l.PID == helperPID {
					found = true
				}
			}
		}
		if !found {
			_ = stdin.Close()
			_ = helper.Wait()
			t.Fatalf("expected helper PID %d in lock report, got: %+v", helperPID, remOut.LockReport)
		}

		// Kill/release helper and remove cleanly.
		_ = stdin.Close()
		_ = helper.Wait()

		out.Reset()
		errBuf.Reset()
		if code := ExecuteWithLauncher([]string{"remove", "feat/locked", "--delete-branch"}, &out, &errBuf, launcher); code != 0 {
			t.Fatalf("remove after unlock failed (%d): %s", code, errBuf.String())
		}
		if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
			t.Errorf("expected worktree %s to be deleted", wtPath)
		}
	})
}

func TestCLIHookSnippetAndCleanDryRun(t *testing.T) {
	repoDir := initTempRepo(t)
	launcher := &mockLauncher{}

	withChdir(t, repoDir, func() {
		var out, errBuf bytes.Buffer
		if code := ExecuteWithLauncher([]string{"hook-snippet", "--agent", "claude"}, &out, &errBuf, launcher); code != 0 {
			t.Fatalf("hook-snippet failed: %s", errBuf.String())
		}
		if !strings.Contains(out.String(), "wtmux status running --agent claude") {
			t.Errorf("unexpected hook snippet: %s", out.String())
		}

		// Create a branch, merge nothing -> merged-only clean sees 0.
		out.Reset()
		errBuf.Reset()
		if code := ExecuteWithLauncher([]string{"add", "feat/done", "--no-open"}, &out, &errBuf, launcher); code != 0 {
			t.Fatalf("add failed: %s", errBuf.String())
		}
		// Since feat/done has no extra commits ahead of main, it IS an ancestor of main!
		out.Reset()
		errBuf.Reset()
		if code := ExecuteWithLauncher([]string{"clean", "--dry-run", "--json"}, &out, &errBuf, launcher); code != 0 {
			t.Fatalf("clean dry-run failed: %s", errBuf.String())
		}
		var cleanRes cleanResultOutput
		if err := json.Unmarshal(out.Bytes(), &cleanRes); err != nil {
			t.Fatalf("unmarshal clean: %v", err)
		}
		if len(cleanRes.RemovedPaths) != 1 {
			t.Fatalf("expected 1 candidate in dry-run, got %+v", cleanRes)
		}
		out.Reset()
		errBuf.Reset()
		if code := ExecuteWithLauncher([]string{"clean", "--yes"}, &out, &errBuf, launcher); code != 0 {
			t.Fatalf("clean --yes failed: %s", errBuf.String())
		}
	})
}

//go:build windows

package lockcheck

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestHelperLockProcess is invoked as a child subprocess to hold an open file handle
// on a target file until stdin is closed.
func TestHelperLockProcess(t *testing.T) {
	if os.Getenv("WTMUX_LOCK_HELPER") != "1" {
		return
	}
	target := os.Getenv("WTMUX_LOCK_FILE")
	f, err := os.OpenFile(target, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		fmt.Fprintf(os.Stderr, "open lock file: %v\n", err)
		os.Exit(2)
	}
	defer f.Close()
	// Signal parent that the file is locked.
	fmt.Println("LOCKED")
	// Wait until parent closes stdin.
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
}

func TestCheckPathDetectsRealWindowsFileLock(t *testing.T) {
	dir := t.TempDir()
	lockedFile := filepath.Join(dir, "busy.txt")
	if err := os.WriteFile(lockedFile, []byte("locked content"), 0o644); err != nil {
		t.Fatalf("write lockedFile: %v", err)
	}
	// Also write an unlocked sibling file to test narrowing accuracy.
	unlockedFile := filepath.Join(dir, "free.txt")
	if err := os.WriteFile(unlockedFile, []byte("free content"), 0o644); err != nil {
		t.Fatalf("write unlockedFile: %v", err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=TestHelperLockProcess")
	cmd.Env = append(os.Environ(), "WTMUX_LOCK_HELPER=1", "WTMUX_LOCK_FILE="+lockedFile)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("StdinPipe: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper: %v", err)
	}
	childPID := uint32(cmd.Process.Pid)

	ready, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || !strings.Contains(ready, "LOCKED") {
		_ = cmd.Process.Kill()
		t.Fatalf("helper did not lock file: ready=%q err=%v", ready, err)
	}

	report, err := CheckPath(dir)
	if err != nil {
		_ = stdin.Close()
		_ = cmd.Wait()
		t.Fatalf("CheckPath failed: %v", err)
	}

	found := false
	for _, lock := range report.Locks {
		if lock.PID == childPID && strings.EqualFold(filepath.Clean(lock.FilePath), filepath.Clean(lockedFile)) {
			found = true
		}
		if strings.EqualFold(filepath.Clean(lock.FilePath), filepath.Clean(unlockedFile)) {
			t.Errorf("unlocked sibling file falsely reported as locked: %+v", lock)
		}
	}
	if !found {
		t.Errorf("expected lock by PID %d on %s, got report: %s", childPID, lockedFile, report.Format())
	}

	// Release lock and confirm directory is clean.
	_ = stdin.Close()
	_ = cmd.Wait()

	reportAfter, err := CheckPath(dir)
	if err != nil {
		t.Fatalf("CheckPath after release failed: %v", err)
	}
	if len(reportAfter.Locks) != 0 {
		t.Errorf("expected 0 locks after release, got: %s", reportAfter.Format())
	}
}

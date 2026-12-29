package terminal

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestBuildWTArgsLayoutsAndCommands(t *testing.T) {
	tests := []struct {
		name string
		req  LaunchRequest
		want []string
	}{
		{
			name: "tab default powershell no cmd",
			req: LaunchRequest{
				Branch:       "feat/auth-v2",
				WorktreePath: `E:\my repos\.wtmux-worktrees\app\feat--auth-v2`,
			},
			want: []string{
				"-w", "0", "new-tab",
				"--title", "[wtmux] feat/auth-v2",
				"-d", `E:\my repos\.wtmux-worktrees\app\feat--auth-v2`,
				"powershell.exe", "-NoLogo",
			},
		},
		{
			name: "split-h pwsh with cmd",
			req: LaunchRequest{
				Branch:       "fix/bug",
				WorktreePath: `E:\work\fix--bug`,
				Layout:       "split-h",
				Shell:        "pwsh",
				Command:      "codex",
			},
			want: []string{
				"-w", "0", "split-pane", "-H",
				"--title", "[wtmux] fix/bug",
				"-d", `E:\work\fix--bug`,
				"pwsh.exe", "-NoLogo", "-NoExit", "-Command", "codex",
			},
		},
		{
			name: "split-v cmd with cmd",
			req: LaunchRequest{
				Branch:       "chore/deps",
				WorktreePath: `E:\work\chore--deps`,
				Layout:       "split-v",
				Shell:        "cmd",
				Command:      "claude",
			},
			want: []string{
				"-w", "0", "split-pane", "-V",
				"--title", "[wtmux] chore/deps",
				"-d", `E:\work\chore--deps`,
				"cmd.exe", "/K", "claude",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := BuildWTArgs(tc.req)
			if err != nil {
				t.Fatalf("BuildWTArgs failed: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v\nwant %v", got, tc.want)
			}
		})
	}
}

func TestFormatCommandQuotesSpaces(t *testing.T) {
	formatted := FormatCommand("wt.exe", []string{"-w", "0", "new-tab", "--title", "[wtmux] feat/a", "-d", `E:\my dir\wt`})
	if !strings.Contains(formatted, `"[wtmux] feat/a"`) {
		t.Errorf("expected quoted title in %s", formatted)
	}
	if !strings.Contains(formatted, `"E:\my dir\wt"`) {
		t.Errorf("expected quoted path with spaces in %s", formatted)
	}
}

func TestLauncherNoOpenAndFallback(t *testing.T) {
	called := false
	l := &RealLauncher{
		LookPath: func(file string) (string, error) {
			return "", errors.New("not found")
		},
		StartCmd: func(exe string, args []string, dir string) error {
			called = true
			return nil
		},
	}

	// NoOpen must never invoke StartCmd.
	res, err := l.Launch(LaunchRequest{
		Branch:       "feat/test",
		WorktreePath: `E:\repo\wt`,
		NoOpen:       true,
	})
	if err != nil {
		t.Fatalf("Launch NoOpen failed: %v", err)
	}
	if called || res.Launched || res.Backend != "none" {
		t.Fatalf("unexpected NoOpen result: called=%v res=%+v", called, res)
	}

	// PrintOnly must never invoke StartCmd.
	res, err = l.Launch(LaunchRequest{
		Branch:       "feat/test",
		WorktreePath: `E:\repo\wt`,
		PrintOnly:    true,
	})
	if err != nil {
		t.Fatalf("Launch PrintOnly failed: %v", err)
	}
	if called || res.Launched || res.Backend != "print" {
		t.Fatalf("unexpected PrintOnly result: called=%v res=%+v", called, res)
	}

	// Missing wt.exe with NoFallback returns cd hint.
	res, err = l.Launch(LaunchRequest{
		Branch:       "feat/test",
		WorktreePath: `E:\repo\wt`,
		NoFallback:   true,
	})
	if err != nil {
		t.Fatalf("Launch NoFallback failed: %v", err)
	}
	if called || res.Launched || !strings.Contains(res.FormattedCmd, `cd "E:\repo\wt"`) {
		t.Fatalf("unexpected fallback result: %+v", res)
	}
}

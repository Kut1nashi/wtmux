package terminal

import (
	"fmt"
	"os/exec"
	"runtime"
	"strings"
)

// LaunchRequest describes how to open a worktree in Windows Terminal (or fallback).
type LaunchRequest struct {
	Branch       string `json:"branch"`
	WorktreePath string `json:"worktree_path"`
	Layout       string `json:"layout"` // tab | split-h | split-v
	Shell        string `json:"shell"`  // powershell | pwsh | cmd
	Command      string `json:"command"`
	WindowID     string `json:"window_id"` // defaults to "0"
	PrintOnly    bool   `json:"print_only"`
	NoOpen       bool   `json:"no_open"`
	NoFallback   bool   `json:"no_fallback"`
}

// LaunchResult records the planned or executed terminal command.
type LaunchResult struct {
	Backend      string   `json:"backend"` // wt | powershell | pwsh | cmd | print | none
	Executable   string   `json:"executable,omitempty"`
	Args         []string `json:"args,omitempty"`
	FormattedCmd string   `json:"formatted_cmd,omitempty"`
	Launched     bool     `json:"launched"`
	FallbackHint string   `json:"fallback_hint,omitempty"`
}

// Launcher abstracts terminal invocation so tests never spawn real UI windows.
type Launcher interface {
	Launch(req LaunchRequest) (*LaunchResult, error)
}

// RealLauncher probes wt.exe and launches Windows Terminal or falls back cleanly.
type RealLauncher struct {
	LookPath func(file string) (string, error)
	StartCmd func(exe string, args []string, dir string) error
}

// NewRealLauncher returns a RealLauncher backed by exec.LookPath and detached exec.Cmd.Start.
func NewRealLauncher() *RealLauncher {
	return &RealLauncher{
		LookPath: exec.LookPath,
		StartCmd: func(exe string, args []string, dir string) error {
			cmd := exec.Command(exe, args...)
			if dir != "" {
				cmd.Dir = dir
			}
			return cmd.Start()
		},
	}
}

// NormalizeDefaults fills default layout, shell, and window ID.
func NormalizeDefaults(req LaunchRequest) LaunchRequest {
	req.Layout = strings.ToLower(strings.TrimSpace(req.Layout))
	if req.Layout == "" {
		req.Layout = "tab"
	}
	req.Shell = strings.ToLower(strings.TrimSpace(req.Shell))
	if req.Shell == "" {
		req.Shell = "powershell"
	}
	if strings.TrimSpace(req.WindowID) == "" {
		req.WindowID = "0"
	}
	req.Command = strings.TrimSpace(req.Command)
	return req
}

// BuildWTArgs constructs exact arguments for wt.exe.
func BuildWTArgs(req LaunchRequest) ([]string, error) {
	req = NormalizeDefaults(req)
	title := fmt.Sprintf("[wtmux] %s", req.Branch)

	args := []string{"-w", req.WindowID}
	switch req.Layout {
	case "tab":
		args = append(args, "new-tab")
	case "split-h":
		args = append(args, "split-pane", "-H")
	case "split-v":
		args = append(args, "split-pane", "-V")
	default:
		return nil, fmt.Errorf("unsupported layout %q (expected tab, split-h, or split-v)", req.Layout)
	}

	args = append(args, "--title", title, "-d", req.WorktreePath)

	shellArgs, err := BuildShellArgs(req.Shell, req.Command)
	if err != nil {
		return nil, err
	}
	args = append(args, shellArgs...)
	return args, nil
}

// BuildShellArgs builds the shell executable and command arguments.
func BuildShellArgs(shell, command string) ([]string, error) {
	shell = strings.ToLower(strings.TrimSpace(shell))
	command = strings.TrimSpace(command)
	switch shell {
	case "powershell":
		if command == "" {
			return []string{"powershell.exe", "-NoLogo"}, nil
		}
		return []string{"powershell.exe", "-NoLogo", "-NoExit", "-Command", command}, nil
	case "pwsh":
		if command == "" {
			return []string{"pwsh.exe", "-NoLogo"}, nil
		}
		return []string{"pwsh.exe", "-NoLogo", "-NoExit", "-Command", command}, nil
	case "cmd":
		if command == "" {
			return []string{"cmd.exe"}, nil
		}
		return []string{"cmd.exe", "/K", command}, nil
	default:
		return nil, fmt.Errorf("unsupported shell %q (expected powershell, pwsh, or cmd)", shell)
	}
}

// FormatCommand renders an executable and argument slice as a copy-pasteable Windows command string.
func FormatCommand(exe string, args []string) string {
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, quoteIfNeeded(exe))
	for _, a := range args {
		parts = append(parts, quoteIfNeeded(a))
	}
	return strings.Join(parts, " ")
}

func quoteIfNeeded(s string) string {
	if s == "" {
		return `""`
	}
	if !strings.ContainsAny(s, " \t\n\"'") {
		return s
	}
	// Escape embedded double quotes for Windows command-line display.
	escaped := strings.ReplaceAll(s, `"`, `\"`)
	return `"` + escaped + `"`
}

// Launch builds and optionally executes the Windows Terminal command.
func (l *RealLauncher) Launch(req LaunchRequest) (*LaunchResult, error) {
	req = NormalizeDefaults(req)
	args, err := BuildWTArgs(req)
	if err != nil {
		return nil, err
	}
	hint := fmt.Sprintf(`cd "%s"`, req.WorktreePath)

	if req.NoOpen {
		return &LaunchResult{
			Backend:      "none",
			Executable:   "wt.exe",
			Args:         args,
			FormattedCmd: FormatCommand("wt.exe", args),
			Launched:     false,
			FallbackHint: hint,
		}, nil
	}

	lookPath := l.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}

	if req.PrintOnly {
		return &LaunchResult{
			Backend:      "print",
			Executable:   "wt.exe",
			Args:         args,
			FormattedCmd: FormatCommand("wt.exe", args),
			Launched:     false,
			FallbackHint: hint,
		}, nil
	}

	if wtPath, err := lookPath("wt.exe"); err == nil && wtPath != "" {
		if l.StartCmd != nil {
			if err := l.StartCmd(wtPath, args, req.WorktreePath); err != nil {
				return nil, fmt.Errorf("launch Windows Terminal: %w", err)
			}
		}
		return &LaunchResult{
			Backend:      "wt",
			Executable:   wtPath,
			Args:         args,
			FormattedCmd: FormatCommand("wt.exe", args),
			Launched:     true,
			FallbackHint: hint,
		}, nil
	}

	// Fallback when wt.exe is not installed.
	if req.NoFallback || runtime.GOOS != "windows" {
		return &LaunchResult{
			Backend:      "print",
			FormattedCmd: hint,
			Launched:     false,
			FallbackHint: hint,
		}, nil
	}

	shellArgs, err := BuildShellArgs(req.Shell, req.Command)
	if err != nil {
		return nil, err
	}
	fbArgs := append([]string{"/C", "start", fmt.Sprintf("[wtmux] %s", req.Branch), "/D", req.WorktreePath}, shellArgs...)
	if l.StartCmd != nil {
		if err := l.StartCmd("cmd.exe", fbArgs, req.WorktreePath); err != nil {
			return &LaunchResult{
				Backend:      "print",
				FormattedCmd: hint,
				Launched:     false,
				FallbackHint: hint,
			}, nil
		}
	}
	return &LaunchResult{
		Backend:      req.Shell,
		Executable:   "cmd.exe",
		Args:         fbArgs,
		FormattedCmd: FormatCommand("cmd.exe", fbArgs),
		Launched:     true,
		FallbackHint: hint,
	}, nil
}

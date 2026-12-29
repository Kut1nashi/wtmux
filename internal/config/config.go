package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const FileName = ".wtmux.toml"

// Config defines project-level declarative settings loaded from .wtmux.toml.
type Config struct {
	BaseBranch    string   `json:"base_branch"`
	WorktreeRoot  string   `json:"worktree_root"`
	CopyFiles     []string `json:"copy_files"`
	SetupCommands []string `json:"setup_commands"`
	DefaultShell  string   `json:"default_shell"`
	DefaultLayout string   `json:"default_layout"`
	AgentCommand  string   `json:"agent_command"`
}

// Default returns the default configuration values.
func Default() Config {
	return Config{
		BaseBranch:    "main",
		WorktreeRoot:  "",
		CopyFiles:     []string{},
		SetupCommands: []string{},
		DefaultShell:  "powershell",
		DefaultLayout: "tab",
		AgentCommand:  "",
	}
}

// DefaultTemplate returns a well-commented .wtmux.toml starter template.
func DefaultTemplate(baseBranch string) string {
	if strings.TrimSpace(baseBranch) == "" {
		baseBranch = "main"
	}
	return fmt.Sprintf(`# wtmux project configuration
# Docs: https://github.com/Kut1nashi/wtmux

# Default base branch when creating or merging worktrees
base_branch = %q

# Optional custom root directory for created worktrees.
# Leave empty to use <repo-parent>/.wtmux-worktrees/<repo-name>/<sanitized-branch>
worktree_root = ""

# Local (often gitignored) files copied from the main repo into each new worktree
copy_files = [
  ".env",
  ".env.local",
  # "config/local.json",
]

# Shell commands executed automatically inside each new worktree after creation
setup_commands = [
  # "npm ci --prefer-offline",
]

# Default shell for newly opened Windows Terminal tabs/panes: powershell | pwsh | cmd
default_shell = "powershell"

# Default Windows Terminal layout: tab | split-h | split-v
default_layout = "tab"

# Optional command/AI agent to launch automatically in the new tab/pane
# Examples: "codex", "claude", "gemini"
agent_command = ""
`, baseBranch)
}

// Load reads .wtmux.toml from repoRoot if present.
// If the file does not exist, Default() is returned with exists=false and nil error.
func Load(repoRoot string) (cfg Config, exists bool, err error) {
	cfg = Default()
	path := filepath.Join(repoRoot, FileName)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, false, nil
		}
		return cfg, false, fmt.Errorf("read %s: %w", path, err)
	}
	if err := Parse(string(data), &cfg); err != nil {
		return cfg, true, fmt.Errorf("parse %s: %w", path, err)
	}
	if err := cfg.Validate(); err != nil {
		return cfg, true, fmt.Errorf("validate %s: %w", path, err)
	}
	return cfg, true, nil
}

// SaveTemplate writes a default .wtmux.toml file into repoRoot.
// Returns an error if the file already exists unless overwrite is true.
func SaveTemplate(repoRoot, baseBranch string, overwrite bool) (string, error) {
	path := filepath.Join(repoRoot, FileName)
	if !overwrite {
		if _, err := os.Stat(path); err == nil {
			return path, fmt.Errorf("%s already exists (use --force to overwrite)", path)
		}
	}
	content := DefaultTemplate(baseBranch)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return path, fmt.Errorf("write %s: %w", path, err)
	}
	return path, nil
}

// Validate checks enum fields and normalizes casing.
func (c *Config) Validate() error {
	c.BaseBranch = strings.TrimSpace(c.BaseBranch)
	c.WorktreeRoot = strings.TrimSpace(c.WorktreeRoot)
	c.DefaultShell = strings.ToLower(strings.TrimSpace(c.DefaultShell))
	c.DefaultLayout = strings.ToLower(strings.TrimSpace(c.DefaultLayout))
	c.AgentCommand = strings.TrimSpace(c.AgentCommand)

	if c.DefaultShell == "" {
		c.DefaultShell = "powershell"
	}
	switch c.DefaultShell {
	case "powershell", "pwsh", "cmd":
	default:
		return fmt.Errorf("invalid default_shell %q (expected powershell, pwsh, or cmd)", c.DefaultShell)
	}

	if c.DefaultLayout == "" {
		c.DefaultLayout = "tab"
	}
	switch c.DefaultLayout {
	case "tab", "split-h", "split-v":
	default:
		return fmt.Errorf("invalid default_layout %q (expected tab, split-h, or split-v)", c.DefaultLayout)
	}

	return nil
}

// Parse parses the supported subset of TOML into cfg without any external dependencies.
// Supported constructs:
//   - # comments (full-line and inline outside quotes)
//   - [section] headers (accepted and ignored for top-level keys)
//   - basic strings ("...") and literal strings ('...')
//   - single-line and multi-line string arrays (["a", "b"])
func Parse(input string, cfg *Config) error {
	// Strip UTF-8 BOM if present.
	input = strings.TrimPrefix(input, "\xef\xbb\xbf")
	lines := strings.Split(strings.ReplaceAll(input, "\r\n", "\n"), "\n")

	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(stripInlineComment(lines[i]))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			// Accept section headers such as [wtmux] gracefully.
			continue
		}

		eqIdx := strings.IndexByte(line, '=')
		if eqIdx < 0 {
			return fmt.Errorf("line %d: expected key = value, got %q", i+1, line)
		}

		key := strings.TrimSpace(line[:eqIdx])
		val := strings.TrimSpace(line[eqIdx+1:])
		if key == "" {
			return fmt.Errorf("line %d: empty key", i+1)
		}

		// Accumulate multi-line arrays until matching closing bracket.
		if strings.HasPrefix(val, "[") && !hasClosingBracketOutsideQuotes(val) {
			var b strings.Builder
			b.WriteString(val)
			closed := false
			for i+1 < len(lines) {
				i++
				next := strings.TrimSpace(stripInlineComment(lines[i]))
				if next == "" {
					continue
				}
				b.WriteByte(' ')
				b.WriteString(next)
				if hasClosingBracketOutsideQuotes(b.String()) {
					closed = true
					break
				}
			}
			if !closed {
				return fmt.Errorf("line %d: unterminated array for key %q", i+1, key)
			}
			val = b.String()
		}

		if err := assignKey(cfg, key, val, i+1); err != nil {
			return err
		}
	}
	return nil
}

func assignKey(cfg *Config, key, rawVal string, lineNo int) error {
	switch key {
	case "base_branch":
		s, err := parseStringValue(rawVal)
		if err != nil {
			return fmt.Errorf("line %d (%s): %w", lineNo, key, err)
		}
		cfg.BaseBranch = s
	case "worktree_root":
		s, err := parseStringValue(rawVal)
		if err != nil {
			return fmt.Errorf("line %d (%s): %w", lineNo, key, err)
		}
		cfg.WorktreeRoot = s
	case "default_shell":
		s, err := parseStringValue(rawVal)
		if err != nil {
			return fmt.Errorf("line %d (%s): %w", lineNo, key, err)
		}
		cfg.DefaultShell = s
	case "default_layout":
		s, err := parseStringValue(rawVal)
		if err != nil {
			return fmt.Errorf("line %d (%s): %w", lineNo, key, err)
		}
		cfg.DefaultLayout = s
	case "agent_command":
		s, err := parseStringValue(rawVal)
		if err != nil {
			return fmt.Errorf("line %d (%s): %w", lineNo, key, err)
		}
		cfg.AgentCommand = s
	case "copy_files":
		arr, err := parseStringArray(rawVal)
		if err != nil {
			return fmt.Errorf("line %d (%s): %w", lineNo, key, err)
		}
		cfg.CopyFiles = arr
	case "setup_commands":
		arr, err := parseStringArray(rawVal)
		if err != nil {
			return fmt.Errorf("line %d (%s): %w", lineNo, key, err)
		}
		cfg.SetupCommands = arr
	default:
		// Ignore unknown keys for forward compatibility.
	}
	return nil
}

func parseStringValue(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if len(raw) < 2 {
		return "", fmt.Errorf("expected quoted string, got %q", raw)
	}
	if strings.HasPrefix(raw, `"`) && strings.HasSuffix(raw, `"`) {
		s, err := strconv.Unquote(raw)
		if err != nil {
			return "", fmt.Errorf("invalid basic string %q: %w", raw, err)
		}
		return s, nil
	}
	if strings.HasPrefix(raw, "'") && strings.HasSuffix(raw, "'") {
		return raw[1 : len(raw)-1], nil
	}
	return "", fmt.Errorf("expected quoted string, got %q", raw)
}

func parseStringArray(raw string) ([]string, error) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, "[") || !strings.HasSuffix(raw, "]") {
		return nil, fmt.Errorf("expected array [...], got %q", raw)
	}
	inner := strings.TrimSpace(raw[1 : len(raw)-1])
	if inner == "" {
		return []string{}, nil
	}

	var result []string
	var cur strings.Builder
	inDouble := false
	inSingle := false
	escaped := false

	flush := func() error {
		token := strings.TrimSpace(cur.String())
		cur.Reset()
		if token == "" {
			return nil
		}
		s, err := parseStringValue(token)
		if err != nil {
			return err
		}
		result = append(result, s)
		return nil
	}

	for i := 0; i < len(inner); i++ {
		ch := inner[i]
		if escaped {
			cur.WriteByte(ch)
			escaped = false
			continue
		}
		if inDouble {
			if ch == '\\' {
				cur.WriteByte(ch)
				escaped = true
				continue
			}
			if ch == '"' {
				inDouble = false
			}
			cur.WriteByte(ch)
			continue
		}
		if inSingle {
			if ch == '\'' {
				inSingle = false
			}
			cur.WriteByte(ch)
			continue
		}
		switch ch {
		case '"':
			inDouble = true
			cur.WriteByte(ch)
		case '\'':
			inSingle = true
			cur.WriteByte(ch)
		case ',':
			if err := flush(); err != nil {
				return nil, err
			}
		default:
			cur.WriteByte(ch)
		}
	}
	if inDouble || inSingle {
		return nil, fmt.Errorf("unterminated string inside array")
	}
	if err := flush(); err != nil {
		return nil, err
	}
	return result, nil
}

func stripInlineComment(line string) string {
	inDouble := false
	inSingle := false
	escaped := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if escaped {
			escaped = false
			continue
		}
		if inDouble {
			if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if ch == '\'' {
				inSingle = false
			}
			continue
		}
		if ch == '"' {
			inDouble = true
		} else if ch == '\'' {
			inSingle = true
		} else if ch == '#' {
			return line[:i]
		}
	}
	return line
}

func hasClosingBracketOutsideQuotes(s string) bool {
	inDouble := false
	inSingle := false
	escaped := false
	depth := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if escaped {
			escaped = false
			continue
		}
		if inDouble {
			if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if ch == '\'' {
				inSingle = false
			}
			continue
		}
		switch ch {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				return true
			}
		}
	}
	return false
}

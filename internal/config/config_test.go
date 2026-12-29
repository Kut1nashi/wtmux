package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseTOML(t *testing.T) {
	input := `
# project config
base_branch = "develop" # inline comment
worktree_root = 'D:\my worktrees'
copy_files = [
  ".env",
  'config/local.json', # comment inside array
  "notes#1.txt",
]
setup_commands = ["echo ready"]
default_shell = "pwsh"
default_layout = "split-v"
agent_command = "claude"
`
	cfg := Default()
	if err := Parse(input, &cfg); err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate failed: %v", err)
	}
	if cfg.BaseBranch != "develop" {
		t.Errorf("BaseBranch = %q, want develop", cfg.BaseBranch)
	}
	if cfg.WorktreeRoot != `D:\my worktrees` {
		t.Errorf("WorktreeRoot = %q, want D:\\my worktrees", cfg.WorktreeRoot)
	}
	wantCopy := []string{".env", "config/local.json", "notes#1.txt"}
	if !reflect.DeepEqual(cfg.CopyFiles, wantCopy) {
		t.Errorf("CopyFiles = %v, want %v", cfg.CopyFiles, wantCopy)
	}
	wantSetup := []string{"echo ready"}
	if !reflect.DeepEqual(cfg.SetupCommands, wantSetup) {
		t.Errorf("SetupCommands = %v, want %v", cfg.SetupCommands, wantSetup)
	}
	if cfg.DefaultShell != "pwsh" {
		t.Errorf("DefaultShell = %q, want pwsh", cfg.DefaultShell)
	}
	if cfg.DefaultLayout != "split-v" {
		t.Errorf("DefaultLayout = %q, want split-v", cfg.DefaultLayout)
	}
	if cfg.AgentCommand != "claude" {
		t.Errorf("AgentCommand = %q, want claude", cfg.AgentCommand)
	}
}

func TestSaveTemplateAndLoad(t *testing.T) {
	dir := t.TempDir()
	path, err := SaveTemplate(dir, "main", false)
	if err != nil {
		t.Fatalf("SaveTemplate failed: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("expected file at %s: %v", path, err)
	}
	// Duplicate without force should fail.
	if _, err := SaveTemplate(dir, "main", false); err == nil {
		t.Fatal("expected error when overwriting without force")
	}
	cfg, exists, err := Load(dir)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if !exists {
		t.Fatal("expected exists=true")
	}
	if cfg.BaseBranch != "main" {
		t.Errorf("BaseBranch = %q, want main", cfg.BaseBranch)
	}
	if len(cfg.CopyFiles) != 2 || cfg.CopyFiles[0] != ".env" {
		t.Errorf("unexpected CopyFiles: %v", cfg.CopyFiles)
	}
}

func TestValidateRejectsInvalidEnums(t *testing.T) {
	cfg := Default()
	cfg.DefaultShell = "bash"
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "default_shell") {
		t.Fatalf("expected default_shell error, got %v", err)
	}
	cfg = Default()
	cfg.DefaultLayout = "floating"
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "default_layout") {
		t.Fatalf("expected default_layout error, got %v", err)
	}
}

func TestLoadMissingReturnsDefault(t *testing.T) {
	cfg, exists, err := Load(filepath.Join(t.TempDir(), "nonexistent"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if exists {
		t.Fatal("expected exists=false")
	}
	if cfg.DefaultShell != "powershell" || cfg.DefaultLayout != "tab" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
}

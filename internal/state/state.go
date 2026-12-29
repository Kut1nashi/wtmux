package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	StatusIdle    = "idle"
	StatusRunning = "running"
	StatusWaiting = "waiting"
	StatusDone    = "done"
	StatusError   = "error"
)

// Entry represents the tracked AI agent state for a single branch/worktree.
type Entry struct {
	Branch    string    `json:"branch"`
	Status    string    `json:"status"`
	Agent     string    `json:"agent,omitempty"`
	Note      string    `json:"note,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// File holds the persisted state map stored under <git-common-dir>/wtmux/state.json.
type File struct {
	Version  int              `json:"version"`
	Branches map[string]Entry `json:"branches"`
}

// Store manages atomic concurrent-safe reads and writes to state.json.
type Store struct {
	path     string
	lockPath string
}

// NewStore creates a Store backed by <gitCommonDir>/wtmux/state.json.
func NewStore(gitCommonDir string) *Store {
	dir := filepath.Join(gitCommonDir, "wtmux")
	return &Store{
		path:     filepath.Join(dir, "state.json"),
		lockPath: filepath.Join(dir, "state.lock"),
	}
}

// Path returns the full path to state.json.
func (s *Store) Path() string {
	return s.path
}

// ValidStatus checks whether status is one of the recognized agent states.
func ValidStatus(status string) (string, error) {
	norm := strings.ToLower(strings.TrimSpace(status))
	switch norm {
	case StatusIdle, StatusRunning, StatusWaiting, StatusDone, StatusError:
		return norm, nil
	default:
		return "", fmt.Errorf("invalid status %q (expected idle, running, waiting, done, or error)", status)
	}
}

// Badge formats a compact status label suitable for CLI tables.
func Badge(status string) string {
	if status == "" {
		return "[IDLE]"
	}
	return "[" + strings.ToUpper(status) + "]"
}

// Load reads state.json. Returns an empty File if state.json does not exist yet.
func (s *Store) Load() (*File, error) {
	data, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return emptyFile(), nil
		}
		return nil, fmt.Errorf("read state file: %w", err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return emptyFile(), nil
	}
	var f File
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("parse state file %s: %w", s.path, err)
	}
	if f.Branches == nil {
		f.Branches = make(map[string]Entry)
	}
	if f.Version == 0 {
		f.Version = 1
	}
	return &f, nil
}

// Set atomically updates or creates the state entry for a branch.
func (s *Store) Set(branch, status, agent, note string) (Entry, error) {
	normStatus, err := ValidStatus(status)
	if err != nil {
		return Entry{}, err
	}
	branch = strings.TrimSpace(branch)
	if branch == "" {
		return Entry{}, errors.New("branch name cannot be empty")
	}

	var saved Entry
	err = s.withLock(func() error {
		f, err := s.Load()
		if err != nil {
			return err
		}
		prev := f.Branches[branch]
		if agent == "" {
			agent = prev.Agent
		}
		saved = Entry{
			Branch:    branch,
			Status:    normStatus,
			Agent:     strings.TrimSpace(agent),
			Note:      strings.TrimSpace(note),
			UpdatedAt: time.Now().UTC(),
		}
		f.Branches[branch] = saved
		return s.saveAtomic(f)
	})
	return saved, err
}

// Delete removes the state entry for a branch if present.
func (s *Store) Delete(branch string) error {
	branch = strings.TrimSpace(branch)
	if branch == "" {
		return nil
	}
	return s.withLock(func() error {
		f, err := s.Load()
		if err != nil {
			return err
		}
		if _, ok := f.Branches[branch]; !ok {
			return nil
		}
		delete(f.Branches, branch)
		return s.saveAtomic(f)
	})
}

// Prune removes state entries whose branch names are not in activeBranches.
// Returns the list of pruned branch names.
func (s *Store) Prune(activeBranches map[string]bool) ([]string, error) {
	var pruned []string
	err := s.withLock(func() error {
		f, err := s.Load()
		if err != nil {
			return err
		}
		for b := range f.Branches {
			if !activeBranches[b] {
				delete(f.Branches, b)
				pruned = append(pruned, b)
			}
		}
		if len(pruned) == 0 {
			return nil
		}
		return s.saveAtomic(f)
	})
	return pruned, err
}

func emptyFile() *File {
	return &File{
		Version:  1,
		Branches: make(map[string]Entry),
	}
}

func (s *Store) ensureDir() error {
	return os.MkdirAll(filepath.Dir(s.path), 0o755)
}

func (s *Store) withLock(fn func() error) error {
	if err := s.ensureDir(); err != nil {
		return fmt.Errorf("create state dir: %w", err)
	}

	const maxAttempts = 50
	var lockFile *os.File
	var err error
	for i := 0; i < maxAttempts; i++ {
		lockFile, err = os.OpenFile(s.lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			break
		}
		// Break stale lock files older than 10s.
		if info, statErr := os.Stat(s.lockPath); statErr == nil && time.Since(info.ModTime()) > 10*time.Second {
			_ = os.Remove(s.lockPath)
		}
		time.Sleep(15 * time.Millisecond)
	}
	if err != nil {
		return fmt.Errorf("acquire state lock %s: %w", s.lockPath, err)
	}
	defer func() {
		_ = lockFile.Close()
		_ = os.Remove(s.lockPath)
	}()

	return fn()
}

func (s *Store) saveAtomic(f *File) error {
	if err := s.ensureDir(); err != nil {
		return fmt.Errorf("create state dir: %w", err)
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal state: %w", err)
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(filepath.Dir(s.path), "state-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp state file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp state file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp state file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp state file: %w", err)
	}

	// On Windows, os.Rename may fail transiently if another reader holds state.json.
	var renameErr error
	for i := 0; i < 15; i++ {
		renameErr = os.Rename(tmpName, s.path)
		if renameErr == nil {
			cleanup = false
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	return fmt.Errorf("commit state file: %w", renameErr)
}

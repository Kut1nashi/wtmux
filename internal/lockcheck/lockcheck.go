package lockcheck

import (
	"fmt"
	"strings"
)

// LockInfo describes a process holding a lock on a file inside a directory.
type LockInfo struct {
	PID         uint32 `json:"pid"`
	ProcessName string `json:"process_name"`
	AppName     string `json:"app_name,omitempty"`
	FilePath    string `json:"file_path"`
}

// Report summarizes file lock diagnostics for a target path.
type Report struct {
	TargetPath   string     `json:"target_path"`
	ScannedFiles int        `json:"scanned_files"`
	Truncated    bool       `json:"truncated,omitempty"`
	Locks        []LockInfo `json:"locks"`
	Unsupported  bool       `json:"unsupported,omitempty"`
}

// Format renders a human-readable diagnostic summary for locked files.
func (r *Report) Format() string {
	if r == nil {
		return ""
	}
	if r.Unsupported {
		return "File lock inspection via Windows Restart Manager is only supported on Windows."
	}
	if len(r.Locks) == 0 {
		msg := fmt.Sprintf("No file locks detected in %s (%d files scanned).", r.TargetPath, r.ScannedFiles)
		if r.Truncated {
			msg += " (scan limit reached)"
		}
		return msg
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Detected %d locked file handle(s) in %s:\n", len(r.Locks), r.TargetPath)
	for _, lock := range r.Locks {
		name := lock.ProcessName
		if name == "" {
			name = lock.AppName
		}
		if name == "" {
			name = "unknown"
		}
		fmt.Fprintf(&b, "  - PID %d (%s) -> %s\n", lock.PID, name, lock.FilePath)
	}
	b.WriteString("Hint: Close the locking process/editor/terminal tab (or run `taskkill /PID <pid> /F`) and retry.")
	return b.String()
}

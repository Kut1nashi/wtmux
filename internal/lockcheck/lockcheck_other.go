//go:build !windows

package lockcheck

// CheckPath is a stub on non-Windows platforms.
func CheckPath(targetPath string) (*Report, error) {
	return &Report{
		TargetPath:  targetPath,
		Locks:       []LockInfo{},
		Unsupported: true,
	}, nil
}

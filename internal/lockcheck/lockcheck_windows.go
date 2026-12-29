//go:build windows

package lockcheck

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"unsafe"
)

const (
	cchRmSessionKey  = 32
	cchRmMaxAppName  = 255
	cchRmMaxSvcName  = 63
	errorMoreData    = 234
	th32csSnapProc   = 0x00000002
	defaultMaxFiles  = 2000
	defaultBatchSize = 64
)

type rmUniqueProcess struct {
	PID              uint32
	ProcessStartTime syscall.Filetime
}

type rmProcessInfo struct {
	Process            rmUniqueProcess
	AppName            [cchRmMaxAppName + 1]uint16
	ServiceShortName   [cchRmMaxSvcName + 1]uint16
	ApplicationType    uint32
	AppStatus          uint32
	TSSessionID        uint32
	Restartable        uint32
}

type processEntry32W struct {
	Size              uint32
	CntUsage          uint32
	ProcessID         uint32
	DefaultHeapID     uintptr
	ModuleID          uint32
	CntThreads        uint32
	ParentProcessID   uint32
	PriClassBase      int32
	Flags             uint32
	ExeFile           [syscall.MAX_PATH]uint16
}

var (
	modRstrtMgr = syscall.NewLazyDLL("rstrtmgr.dll")
	procRmStart = modRstrtMgr.NewProc("RmStartSession")
	procRmReg   = modRstrtMgr.NewProc("RmRegisterResources")
	procRmList  = modRstrtMgr.NewProc("RmGetList")
	procRmEnd   = modRstrtMgr.NewProc("RmEndSession")

	modKernel32             = syscall.NewLazyDLL("kernel32.dll")
	procCreateToolhelp32    = modKernel32.NewProc("CreateToolhelp32Snapshot")
	procProcess32FirstW     = modKernel32.NewProc("Process32FirstW")
	procProcess32NextW      = modKernel32.NewProc("Process32NextW")
)

// CheckPath scans a file or directory using Windows Restart Manager (rstrtmgr.dll)
// and enriches process names via CreateToolhelp32Snapshot (kernel32.dll).
func CheckPath(targetPath string) (*Report, error) {
	absPath, err := filepath.Abs(targetPath)
	if err != nil {
		return nil, err
	}
	report := &Report{
		TargetPath: absPath,
		Locks:      []LockInfo{},
	}

	info, err := os.Stat(absPath)
	if err != nil {
		return report, err
	}

	var files []string
	if !info.IsDir() {
		files = []string{absPath}
	} else {
		err = filepath.WalkDir(absPath, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			if d.IsDir() {
				// Skip huge VCS internal object dirs unless explicitly checking a file.
				if strings.EqualFold(d.Name(), ".git") {
					return filepath.SkipDir
				}
				return nil
			}
			files = append(files, path)
			if len(files) >= defaultMaxFiles {
				report.Truncated = true
				return fs.SkipAll
			}
			return nil
		})
		if err != nil && err != fs.SkipAll {
			return report, err
		}
	}

	report.ScannedFiles = len(files)
	if len(files) == 0 {
		return report, nil
	}

	procNames := snapshotProcessNames()
	seen := make(map[string]bool)

	for start := 0; start < len(files); start += defaultBatchSize {
		end := start + defaultBatchSize
		if end > len(files) {
			end = len(files)
		}
		batch := files[start:end]

		// Fast path: check entire batch in a single Restart Manager call.
		procs, err := queryLockingProcesses(batch)
		if err != nil || len(procs) == 0 {
			continue
		}

		// Narrow down which exact file(s) in the batch are locked.
		for _, f := range batch {
			fProcs, fErr := queryLockingProcesses([]string{f})
			if fErr != nil || len(fProcs) == 0 {
				continue
			}
			for _, p := range fProcs {
				key := fmt.Sprintf("%d|%s", p.PID, strings.ToLower(f))
				if seen[key] {
					continue
				}
				seen[key] = true
				exeName := procNames[p.PID]
				if exeName == "" {
					exeName = p.AppName
				}
				report.Locks = append(report.Locks, LockInfo{
					PID:         p.PID,
					ProcessName: exeName,
					AppName:     p.AppName,
					FilePath:    f,
				})
			}
		}
	}

	sort.Slice(report.Locks, func(i, j int) bool {
		if report.Locks[i].PID != report.Locks[j].PID {
			return report.Locks[i].PID < report.Locks[j].PID
		}
		return report.Locks[i].FilePath < report.Locks[j].FilePath
	})
	return report, nil
}

type rawLockProc struct {
	PID     uint32
	AppName string
}

func queryLockingProcesses(files []string) ([]rawLockProc, error) {
	if len(files) == 0 {
		return nil, nil
	}
	var sessionHandle uint32
	var sessionKey [cchRmSessionKey + 1]uint16

	r1, _, _ := procRmStart.Call(
		uintptr(unsafe.Pointer(&sessionHandle)),
		0,
		uintptr(unsafe.Pointer(&sessionKey[0])),
	)
	if r1 != 0 {
		return nil, fmt.Errorf("RmStartSession failed with code %d", r1)
	}
	defer procRmEnd.Call(uintptr(sessionHandle))

	ptrs := make([]*uint16, 0, len(files))
	for _, f := range files {
		p, err := syscall.UTF16PtrFromString(f)
		if err != nil {
			continue
		}
		ptrs = append(ptrs, p)
	}
	if len(ptrs) == 0 {
		return nil, nil
	}

	r1, _, _ = procRmReg.Call(
		uintptr(sessionHandle),
		uintptr(len(ptrs)),
		uintptr(unsafe.Pointer(&ptrs[0])),
		0, 0,
		0, 0,
	)
	runtime.KeepAlive(ptrs)
	if r1 != 0 {
		return nil, fmt.Errorf("RmRegisterResources failed with code %d", r1)
	}

	var nNeeded uint32
	var nCount uint32 = 16
	var rebootReasons uint32

	for attempt := 0; attempt < 4; attempt++ {
		if nCount == 0 {
			nCount = 16
		}
		buf := make([]rmProcessInfo, nCount)
		r1, _, _ = procRmList.Call(
			uintptr(sessionHandle),
			uintptr(unsafe.Pointer(&nNeeded)),
			uintptr(unsafe.Pointer(&nCount)),
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(unsafe.Pointer(&rebootReasons)),
		)
		if r1 == 0 {
			out := make([]rawLockProc, 0, nCount)
			for i := uint32(0); i < nCount; i++ {
				out = append(out, rawLockProc{
					PID:     buf[i].Process.PID,
					AppName: syscall.UTF16ToString(buf[i].AppName[:]),
				})
			}
			return out, nil
		}
		if r1 == errorMoreData {
			nCount = nNeeded + 4
			continue
		}
		return nil, fmt.Errorf("RmGetList failed with code %d", r1)
	}
	return nil, nil
}

func snapshotProcessNames() map[uint32]string {
	result := make(map[uint32]string)
	snap, _, _ := procCreateToolhelp32.Call(uintptr(th32csSnapProc), 0)
	if snap == uintptr(syscall.InvalidHandle) || snap == 0 {
		return result
	}
	defer syscall.CloseHandle(syscall.Handle(snap))

	var entry processEntry32W
	entry.Size = uint32(unsafe.Sizeof(entry))

	r1, _, _ := procProcess32FirstW.Call(snap, uintptr(unsafe.Pointer(&entry)))
	for r1 != 0 {
		name := syscall.UTF16ToString(entry.ExeFile[:])
		if entry.ProcessID != 0 && name != "" {
			result[entry.ProcessID] = name
		}
		entry.Size = uint32(unsafe.Sizeof(entry))
		r1, _, _ = procProcess32NextW.Call(snap, uintptr(unsafe.Pointer(&entry)))
	}
	return result
}

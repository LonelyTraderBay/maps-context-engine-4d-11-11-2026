package integration

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const revisionSampleInterval = 200 * time.Millisecond

type revisionResources struct {
	Duration                time.Duration
	PeakTreeRSS, PeakWAL    uint64
	PeakStateBytes          uint64
	FreeBefore, MinFree     uint64
	ReadBytes, WrittenBytes uint64
	Samples                 int
}

func revisionDiskFree(path string) (uint64, error) {
	root, err := windows.UTF16PtrFromString(filepath.VolumeName(path) + `\`)
	if err != nil {
		return 0, err
	}
	var available uint64
	err = windows.GetDiskFreeSpaceEx(root, &available, nil, nil)
	return available, err
}

func measureRevisionCommand(ctx context.Context, statePath string, reserve uint64, cmd *exec.Cmd, progress ...io.Writer) ([]byte, revisionResources, error) {
	var out revisionResources
	var err error
	out.FreeBefore, err = revisionDiskFree(statePath)
	if err != nil || out.FreeBefore <= reserve {
		return nil, out, errors.Join(errors.New("revision test has insufficient free space"), err)
	}
	out.MinFree = out.FreeBefore
	var output bytes.Buffer
	writer := io.MultiWriter(append([]io.Writer{&output}, progress...)...)
	cmd.Stdout, cmd.Stderr = writer, writer
	started := time.Now()
	if err := cmd.Start(); err != nil {
		return nil, out, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	timer := time.NewTicker(revisionSampleInterval)
	defer timer.Stop()
	seen := make(map[uint32]windows.IO_COUNTERS)
	sample := func() error {
		free, err := revisionDiskFree(statePath)
		if err != nil || free <= reserve {
			return errors.Join(errors.New("revision test reached its free-space reserve"), err)
		}
		out.MinFree = min(out.MinFree, free)
		rss, err := sampleRevisionProcessTree(uint32(cmd.Process.Pid), seen)
		if err != nil {
			return err
		}
		state, wal, err := revisionStateBytes(statePath)
		if err != nil {
			return err
		}
		out.PeakTreeRSS, out.PeakStateBytes, out.PeakWAL = max(out.PeakTreeRSS, rss), max(out.PeakStateBytes, state), max(out.PeakWAL, wal)
		out.Samples++
		return nil
	}
	if err := sample(); err != nil {
		_ = cmd.Process.Kill()
		return nil, out, errors.Join(err, <-done)
	}
	for {
		select {
		case err = <-done:
			out.Duration = time.Since(started)
			for _, counters := range seen {
				out.ReadBytes += counters.ReadTransferCount
				out.WrittenBytes += counters.WriteTransferCount
			}
			return output.Bytes(), out, err
		case <-timer.C:
			if err := sample(); err != nil {
				_ = cmd.Process.Kill()
				waitErr := <-done
				return output.Bytes(), out, errors.Join(err, waitErr)
			}
		case <-ctx.Done():
			_ = cmd.Process.Kill()
			waitErr := <-done
			return output.Bytes(), out, errors.Join(ctx.Err(), waitErr)
		}
	}
}

func revisionStateBytes(root string) (total, wal uint64, err error) {
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if errors.Is(err, os.ErrNotExist) {
			return nil // The running owner may remove a scratch entry.
		}
		if err != nil {
			return err
		}
		if entry.IsDir() || !entry.Type().IsRegular() {
			return nil
		}
		info, err := entry.Info()
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		size := uint64(info.Size())
		total += size
		if strings.HasSuffix(path, "-wal") {
			wal += size
		}
		return nil
	})
	return
}

type revisionProcessMemory struct {
	Size, PageFaults               uint32
	PeakWorkingSet, WorkingSet     uintptr
	PeakPagedPool, PagedPool       uintptr
	PeakNonPagedPool, NonPagedPool uintptr
	Pagefile, PeakPagefile         uintptr
}

var revisionMemoryInfo = windows.NewLazySystemDLL("kernel32.dll").NewProc("K32GetProcessMemoryInfo")
var revisionIOCounters = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetProcessIoCounters")

func sampleRevisionProcessTree(root uint32, seen map[uint32]windows.IO_COUNTERS) (uint64, error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(snapshot)
	children := make(map[uint32][]uint32)
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		children[entry.ParentProcessID] = append(children[entry.ParentProcessID], entry.ProcessID)
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return 0, err
	}
	var rss uint64
	processes := []uint32{root}
	visited := make(map[uint32]bool)
	for len(processes) != 0 {
		pid := processes[len(processes)-1]
		processes = processes[:len(processes)-1]
		if visited[pid] {
			continue
		}
		visited[pid] = true
		processes = append(processes, children[pid]...)
		process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
		if err != nil {
			continue // A worker may finish between snapshot and sample.
		}
		var counters windows.IO_COUNTERS
		if ok, _, _ := revisionIOCounters.Call(uintptr(process), uintptr(unsafe.Pointer(&counters))); ok != 0 {
			seen[pid] = counters
		}
		memory := revisionProcessMemory{Size: uint32(unsafe.Sizeof(revisionProcessMemory{}))}
		if ok, _, _ := revisionMemoryInfo.Call(uintptr(process), uintptr(unsafe.Pointer(&memory)), uintptr(memory.Size)); ok != 0 {
			rss += uint64(memory.WorkingSet)
		}
		_ = windows.CloseHandle(process)
	}
	return rss, nil
}

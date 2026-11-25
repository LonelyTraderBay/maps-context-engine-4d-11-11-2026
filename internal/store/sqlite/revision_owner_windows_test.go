package sqlite

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"golang.org/x/sys/windows"
	"os"
	"testing"
	"time"
	"unsafe"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/store/sqlite/index"
)

func TestWindowsLargeRevisionCrashWorker(t *testing.T) {
	installation := os.Getenv("MCE4D_WIN_LARGE_CRASH_ROOT")
	if installation == "" {
		return
	}
	point := os.Getenv("MCE4D_WIN_LARGE_CRASH_POINT")
	rev := os.Getenv("MCE4D_WIN_LARGE_CRASH_REVISION")
	request := WindowsRevisionRequest{Installation: installation, Worktree: os.Getenv("MCE4D_WIN_LARGE_CRASH_WORKTREE"),
		Profile: os.Getenv("MCE4D_WIN_LARGE_CRASH_PROFILE"), Revision: rev, MaxDatabaseBytes: 16 << 20}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	finish := func(boundary string) {
		if boundary == point {
			os.Exit(79)
		}
	}
	result, err := runWindowsRevisionPublication(ctx, request, func(scope WindowsRevisionBuildScope) (index.RevisionManifest, error) {
		body := []byte("revision " + rev + "\n")
		file := fmt.Sprintf("%x", sha256.Sum256(body))
		before, err := scope.Stage.Checkpoint(ctx)
		if err != nil {
			return index.RevisionManifest{}, err
		}
		want := os.Getenv("MCE4D_WIN_LARGE_CRASH_EXPECT")
		if want == "committed" && (!before.Complete || before.Batches != 1) || want == "open" && (before.Complete || before.Batches != 0) {
			return index.RevisionManifest{}, fmt.Errorf("unexpected checkpoint for %s: %+v", want, before)
		}
		finish("before-batch")
		if err := scope.Stage.CommitBatch(ctx, index.RevisionStageBatch{Number: 1, Complete: true, Parts: []index.RevisionStagePart{
			{Entry: 1, Path: "source.dart", Data: body, FileSize: int64(len(body)), FileSHA256: file},
		}}); err != nil {
			return index.RevisionManifest{}, err
		}
		finish("after-batch")
		digest := sha256.New()
		enc := json.NewEncoder(digest)
		if err := enc.Encode([]any{1, scope.Digest}); err != nil {
			return index.RevisionManifest{}, err
		}
		if err := enc.Encode([]any{1, "source.dart", len(body), file, ""}); err != nil {
			return index.RevisionManifest{}, err
		}
		return index.RevisionManifest{Digest: fmt.Sprintf("%x", digest.Sum(nil)), Entries: 1, SourceFiles: 1, SourceBytes: int64(len(body))}, nil
	}, finish)
	if err != nil || point != "" {
		t.Fatalf("worker result at %q: %+v, %v", point, result, err)
	}
	if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsLargeRevisionReadWorker(t *testing.T) {
	installation := os.Getenv("MCE4D_WIN_LARGE_READ_ROOT")
	if installation == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	hash := os.Getenv("MCE4D_WIN_LARGE_READ_HASH")
	volume, err := ReadWindowsPublishedRevision(ctx, installation, os.Getenv("MCE4D_WIN_LARGE_READ_WORKTREE"),
		os.Getenv("MCE4D_WIN_LARGE_READ_PROFILE"), func(p WindowsRevisionPublication, stage *index.RevisionStage) error {
			if p.Revision != os.Getenv("MCE4D_WIN_LARGE_READ_REVISION") {
				return fmt.Errorf("wrong active revision: %s", p.Revision)
			}
			out, err := stage.ReadSourceRange(ctx, index.RevisionSourceRangeRequest{Path: "source.dart", FileSHA256: hash, Start: 0, End: 7})
			if err != nil || string(out.Data) != "package" || out.ChunksRead != 1 {
				return fmt.Errorf("range source: size=%d chunks=%d, %w", len(out.Data), out.ChunksRead, err)
			}
			if _, err := stage.ReadSourceRange(ctx, index.RevisionSourceRangeRequest{Path: "source.dart", FileSHA256: hash, End: (128 << 10) + 1}); err == nil {
				return fmt.Errorf("oversized source response admitted")
			}
			return nil
		})
	if err != nil {
		t.Fatal(err)
	}
	// PROCESS_MEMORY_COUNTERS from psapi.h, using the worker's own process.
	var counters struct {
		size, pageFaultCount                                                                                         uint32
		peakWorkingSet, workingSet, peakPagedPool, pagedPool, peakNonPagedPool, nonPagedPool, pagefile, peakPagefile uintptr
	}
	counters.size = uint32(unsafe.Sizeof(counters))
	getInfo := windows.NewLazySystemDLL("psapi.dll").NewProc("GetProcessMemoryInfo")
	ok, _, callErr := getInfo.Call(uintptr(windows.CurrentProcess()), uintptr(unsafe.Pointer(&counters)), uintptr(counters.size))
	if ok == 0 {
		t.Fatal(callErr)
	}
	if err := json.NewEncoder(os.Stdout).Encode(struct {
		WindowsRevisionReadVolume
		PeakRSS uint64
	}{volume, uint64(counters.peakWorkingSet)}); err != nil {
		t.Fatal(err)
	}
}

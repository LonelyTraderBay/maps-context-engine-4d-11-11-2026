package index

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/inventory"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/model"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/policy"
)

type RevisionCaptureInput struct {
	Tree         io.Reader
	Open         func(context.Context, string) (io.ReadCloser, error)
	Proof        io.ReadWriteSeeker
	MaxFileBytes int
	Authorize    func(context.Context, string) error
	Reuse        func(context.Context, []inventory.RevisionTreeEntry) (map[int64]RevisionStagePart, error)
	// FinishTree verifies the process outcome after the metadata stream EOF.
	FinishTree func() error
	Progress   func(RevisionCaptureProgress) error
}

type RevisionCaptureProgress struct {
	InventoryComplete                    bool
	Entries, SourceFiles, SourceBytes    int64
	InventoryTime, SourceTime, WriteTime time.Duration
}

var ErrRevisionLFSContent = errors.New("Git LFS object content is unavailable")

const revisionInventoryPage = 192

// CaptureRevision consumes only transports whose owner has already verified
// the commit and object source. A resumed job reconciles committed
// membership with Git metadata, then reads source beginning at its frontier.
func (s *RevisionStage) CaptureRevision(ctx context.Context, input RevisionCaptureInput) (RevisionManifest, error) {
	if s == nil || s.sealed || ctx == nil || input.Tree == nil || input.Open == nil ||
		input.Proof == nil || input.Authorize == nil || input.FinishTree == nil {
		return RevisionManifest{}, ErrInvalidStore
	}
	scanner, err := policy.NewScanner(input.MaxFileBytes)
	if err != nil {
		return RevisionManifest{}, err
	}
	tree := inventory.NewRevisionTreeReader(input.Tree)
	var manifest RevisionManifest
	digest := sha256.New()
	encoder := json.NewEncoder(digest)
	if err := encoder.Encode([]any{1, s.binding}); err != nil {
		return RevisionManifest{}, err
	}
	checkpoint, err := s.captureResumeCheckpoint(ctx)
	if err != nil {
		return RevisionManifest{}, err
	}
	batch := RevisionStageBatch{Number: checkpoint.Batches + 1}
	pressure := 0
	var inventoryTime, sourceTime, writeTime time.Duration
	report := func(done bool) error {
		if input.Progress == nil {
			return nil
		}
		return input.Progress(RevisionCaptureProgress{
			InventoryComplete: done, Entries: manifest.Entries, SourceFiles: manifest.SourceFiles, SourceBytes: manifest.SourceBytes,
			InventoryTime: inventoryTime, SourceTime: sourceTime, WriteTime: writeTime,
		})
	}
	flush := func(done bool) error {
		batch.Complete = done
		start := time.Now()
		if err := s.CommitBatch(ctx, batch); err != nil {
			return err
		}
		writeTime += time.Since(start)
		batch = RevisionStageBatch{Number: batch.Number + 1}
		pressure = 0
		return report(done)
	}
	add := func(item RevisionStagePart) error {
		if len(batch.Parts) >= s.captureBatchParts || pressure+len(item.Data)+len(item.Path) > 4<<20 {
			if err := flush(false); err != nil {
				return err
			}
		}
		pressure += len(item.Data) + len(item.Path)
		batch.Parts = append(batch.Parts, item)
		return nil
	}
	for {
		start := time.Now()
		page, err := tree.ReadPage(ctx, revisionInventoryPage)
		inventoryTime += time.Since(start)
		if err != nil {
			return RevisionManifest{}, err
		}
		start = time.Now()
		prior, err := s.readRevisionResumePage(ctx, checkpoint, page.Entries)
		inventoryTime += time.Since(start)
		if err != nil {
			return RevisionManifest{}, err
		}
		var reusable map[int64]RevisionStagePart
		if input.Reuse != nil {
			start := time.Now()
			eligible := make([]inventory.RevisionTreeEntry, 0, len(page.Entries))
			for _, entry := range page.Entries {
				if entry.Sequence <= checkpoint.CompletedFiles || checkpoint.Complete ||
					entry.Mode != "100644" && entry.Mode != "100755" || entry.Size > int64(input.MaxFileBytes) || policy.CheckPath(entry.Path) != nil {
					continue
				}
				err := input.Authorize(ctx, entry.Path)
				if errors.Is(err, policy.ErrDeniedPath) {
					continue
				}
				if err != nil {
					return RevisionManifest{}, err
				}
				eligible = append(eligible, entry)
			}
			reusable, err = input.Reuse(ctx, eligible)
			if err != nil {
				return RevisionManifest{}, err
			}
			sourceTime += time.Since(start)
		}
		for _, entry := range page.Entries {
			start, beforeWrite := time.Now(), writeTime
			var item RevisionStagePart
			switch {
			case entry.Sequence <= checkpoint.CompletedFiles:
				item, err = matchRevisionResumeEntry(ctx, input, entry, prior[entry.Sequence])
			case checkpoint.Complete:
				err = ErrRevisionStageConflict
			case entry.Sequence == checkpoint.CompletedFiles+1 && checkpoint.NextOffset > 0:
				item, err = captureUnfinishedRevisionEntry(ctx, input, scanner, entry, prior[entry.Sequence], checkpoint.NextOffset, add)
			default:
				item, err = captureRevisionEntry(ctx, input, scanner, entry, reusable[entry.Sequence], add)
			}
			sourceTime += time.Since(start) - (writeTime - beforeWrite)
			if err != nil {
				return RevisionManifest{}, err
			}
			if item.Exclusion == "" {
				if item.FileSize > math.MaxInt64-manifest.SourceBytes {
					return RevisionManifest{}, ErrCaptureLimit
				}
				manifest.SourceFiles++
				manifest.SourceBytes += item.FileSize
			}
			manifest.Entries++
			if err := encoder.Encode([]any{item.Entry, item.Path, item.FileSize, item.FileSHA256, item.Exclusion}); err != nil {
				return RevisionManifest{}, err
			}
		}
		if page.Complete {
			break
		}
	}
	if err := input.FinishTree(); err != nil {
		return RevisionManifest{}, err
	}
	switch {
	case manifest.Entries < checkpoint.CompletedFiles || checkpoint.NextOffset > 0 && manifest.Entries == checkpoint.CompletedFiles:
		return RevisionManifest{}, ErrRevisionStageConflict
	case checkpoint.Complete:
		err = report(true)
	default:
		err = flush(true)
	}
	if err != nil {
		return RevisionManifest{}, err
	}
	manifest.Digest = hex.EncodeToString(digest.Sum(nil))
	return manifest, nil
}

func captureRevisionEntry(ctx context.Context, input RevisionCaptureInput, scanner *policy.Scanner, entry inventory.RevisionTreeEntry, reuse RevisionStagePart,
	add func(RevisionStagePart) error) (RevisionStagePart, error) {
	item, err := revisionEntryBoundary(ctx, input, entry)
	if err != nil {
		return RevisionStagePart{}, err
	}
	if item.Exclusion == "" {
		if reuse.Entry != 0 {
			if reuse.Entry != entry.Sequence || reuse.Path != entry.Path || reuse.FileSize != entry.Size || reuse.ObjectID != entry.ObjectID || reuse.Origin == nil {
				return RevisionStagePart{}, ErrRevisionStageConflict
			}
			return reuse, add(reuse)
		}
		err := inventory.StreamRevisionBlob(ctx, entry, input.MaxFileBytes, scanner, input.Authorize, input.Open, input.Proof,
			func(hash string, offset int64, raw []byte) error {
				if offset == 0 && int64(len(raw)) == entry.Size && isRevisionLFSPointer(raw) {
					return ErrRevisionLFSContent
				}
				item.FileSHA256 = hash
				item.ObjectID = entry.ObjectID
				part := item
				part.Offset, part.Data = offset, bytes.Clone(raw)
				return add(part)
			})
		switch {
		case err == nil:
			return item, nil
		case item.FileSHA256 != "":
			// A stopped capture cannot reclassify partially written ranges.
			return RevisionStagePart{}, err
		case errors.Is(err, policy.ErrSecretBlocked):
			item.Exclusion = "content_policy"
		case errors.Is(err, policy.ErrInvalidText):
			item.Exclusion = "binary"
		default:
			return RevisionStagePart{}, err
		}
	}
	return item, add(item)
}

func revisionEntryBoundary(ctx context.Context, input RevisionCaptureInput, entry inventory.RevisionTreeEntry) (RevisionStagePart, error) {
	item := RevisionStagePart{Entry: entry.Sequence, Path: entry.Path, FileSize: max(0, entry.Size)}
	pathErr := input.Authorize(ctx, entry.Path)
	if pathErr != nil && !errors.Is(pathErr, policy.ErrDeniedPath) {
		return RevisionStagePart{}, pathErr
	}
	switch {
	case errors.Is(pathErr, policy.ErrDeniedPath), policy.CheckPath(entry.Path) != nil:
		item.Path, item.FileSize, item.Exclusion = "", 0, "path_policy"
	case entry.Mode != "100644" && entry.Mode != "100755":
		item.Exclusion = "unsupported"
	case entry.Size > int64(input.MaxFileBytes):
		return RevisionStagePart{}, policy.ErrContentLimit
	}
	return item, nil
}

func isRevisionLFSPointer(raw []byte) bool {
	if len(raw) > 1024 {
		return false
	}
	lines := strings.Split(strings.TrimSuffix(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n"), "\n")
	if len(lines) != 3 || lines[0] != "version https://git-lfs.github.com/spec/v1" {
		return false
	}
	object, ok := strings.CutPrefix(lines[1], "oid sha256:")
	if !ok || !model.ValidDigest(object) {
		return false
	}
	count, ok := strings.CutPrefix(lines[2], "size ")
	size, err := strconv.ParseInt(count, 10, 64)
	return ok && err == nil && size >= 0
}

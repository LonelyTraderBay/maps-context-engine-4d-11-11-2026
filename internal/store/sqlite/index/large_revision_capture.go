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
	// FinishTree verifies the process outcome after the metadata stream EOF.
	FinishTree func() error
	Progress   func(RevisionCaptureProgress) error
}

type RevisionCaptureProgress struct {
	InventoryComplete                 bool
	Entries, SourceFiles, SourceBytes int64
}

var errRevisionLFSContent = errors.New("Git LFS object content is unavailable")

// CaptureRevision consumes only transports whose owner has already verified
// the commit and object source. Grouping is stable across restarts so the
// staged writer can prove an earlier batch instead of writing it twice.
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
	batch := RevisionStageBatch{Number: 1}
	pressure := 0
	flush := func(done bool) error {
		batch.Complete = done
		if err := s.CommitBatch(ctx, batch); err != nil {
			return err
		}
		batch = RevisionStageBatch{Number: batch.Number + 1}
		pressure = 0
		if input.Progress != nil {
			return input.Progress(RevisionCaptureProgress{done, manifest.Entries, manifest.SourceFiles, manifest.SourceBytes})
		}
		return nil
	}
	add := func(item RevisionStagePart) error {
		if len(batch.Parts) >= 96 || pressure+len(item.Data)+len(item.Path) > 4<<20 {
			if err := flush(false); err != nil {
				return err
			}
		}
		pressure += len(item.Data) + len(item.Path)
		batch.Parts = append(batch.Parts, item)
		return nil
	}
	for {
		page, err := tree.ReadPage(ctx, 128)
		if err != nil {
			return RevisionManifest{}, err
		}
		for _, entry := range page.Entries {
			item, err := captureRevisionEntry(ctx, input, scanner, entry, add)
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
	if err := flush(true); err != nil {
		return RevisionManifest{}, err
	}
	manifest.Digest = hex.EncodeToString(digest.Sum(nil))
	return manifest, nil
}

func captureRevisionEntry(ctx context.Context, input RevisionCaptureInput, scanner *policy.Scanner, entry inventory.RevisionTreeEntry,
	add func(RevisionStagePart) error) (RevisionStagePart, error) {
	item := RevisionStagePart{Entry: entry.Sequence, Path: entry.Path, FileSize: max(0, entry.Size)}
	pathErr := errors.Join(policy.CheckPath(entry.Path), input.Authorize(ctx, entry.Path))
	if pathErr != nil && !errors.Is(pathErr, policy.ErrDeniedPath) {
		return RevisionStagePart{}, pathErr
	}
	switch {
	case errors.Is(pathErr, policy.ErrDeniedPath):
		item.Path, item.FileSize, item.Exclusion = "", 0, "path_policy"
	case entry.Mode != "100644" && entry.Mode != "100755":
		item.Exclusion = "unsupported"
	default:
		err := inventory.StreamRevisionBlob(ctx, entry, input.MaxFileBytes, scanner, input.Authorize, input.Open, input.Proof,
			func(hash string, offset int64, raw []byte) error {
				if offset == 0 && int64(len(raw)) == entry.Size && isRevisionLFSPointer(raw) {
					return errRevisionLFSContent
				}
				item.FileSHA256 = hash
				part := item
				part.Offset, part.Data = offset, bytes.Clone(raw)
				return add(part)
			})
		switch {
		case err == nil:
			return item, nil
		case item.FileSHA256 != "":
			// An interruption after any admitted ranges is always retriable
			// or a capture failure. It cannot be reinterpreted as exclusion.
			return RevisionStagePart{}, err
		case errors.Is(err, policy.ErrSecretBlocked):
			item.Exclusion = "content_policy"
		case errors.Is(err, policy.ErrInvalidText):
			item.Exclusion = "binary"
		case errors.Is(err, errRevisionLFSContent), errors.Is(err, inventory.ErrRevisionObjectMissing):
			item.Exclusion = "missing"
		default:
			return RevisionStagePart{}, err
		}
	}
	return item, add(item)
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

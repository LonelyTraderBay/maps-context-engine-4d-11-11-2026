package index

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/model"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/policy"
)

type RevisionManifest struct {
	Digest      string
	Entries     int64
	SourceFiles int64
	SourceBytes int64
}

// Manifest streams metadata for completed staging before sealing. It never
// reads source bodies. The publisher must compare it to the pinned inventory.
func (s *RevisionStage) Manifest(ctx context.Context) (RevisionManifest, error) {
	if s == nil || s.sealed {
		return RevisionManifest{}, ErrInvalidStore
	}
	var manifest RevisionManifest
	hash := sha256.New()
	encoder := json.NewEncoder(hash)
	if err := encoder.Encode([]any{1, s.binding}); err != nil {
		return RevisionManifest{}, err
	}
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		state, err := s.readCheckpoint(ctx, tx)
		if err != nil {
			return err
		}
		if !state.Complete {
			return ErrRevisionStageConflict
		}
		rows, err := tx.QueryContext(ctx, `
SELECT entry, coalesce(path,''), byte_length, coalesce(hash,''), coalesce(exclusion,'')
FROM revision_stage_files ORDER BY entry`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var item RevisionStagePart
			if err := rows.Scan(&item.Entry, &item.Path, &item.FileSize, &item.FileSHA256, &item.Exclusion); err != nil {
				return err
			}
			if item.Entry < 1 || item.Entry-1 != manifest.Entries || item.Entry > state.CompletedFiles || item.FileSize < 0 {
				return ErrRevisionStageConflict
			}
			if item.Exclusion != "" {
				if err := validateRevisionStagePart(item); err != nil {
					return ErrRevisionStageConflict
				}
			} else {
				if !model.ValidDigest(item.FileSHA256) || policy.CheckPath(item.Path) != nil || item.FileSize > math.MaxInt64-manifest.SourceBytes {
					return ErrRevisionStageConflict
				}
				manifest.SourceFiles++
				manifest.SourceBytes += item.FileSize
			}
			if err := encoder.Encode([]any{item.Entry, item.Path, item.FileSize, item.FileSHA256, item.Exclusion}); err != nil {
				return err
			}
			manifest.Entries++
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if manifest.Entries != state.CompletedFiles {
			return ErrRevisionStageConflict
		}
		return nil
	})
	if err != nil {
		return RevisionManifest{}, err
	}
	manifest.Digest = hex.EncodeToString(hash.Sum(nil))
	return manifest, nil
}

type RevisionInventoryFile struct {
	Entry, Bytes            int64
	Path, SHA256, Exclusion string
}

// VisitRevisionInventory streams authorized metadata in original capture order.
// It returns digests and reasons only. A denied path remains redacted.
func (s *RevisionStage) VisitRevisionInventory(ctx context.Context, use func(RevisionInventoryFile) error) error {
	if use == nil {
		return ErrInvalidStore
	}
	return s.transaction(ctx, func(tx *sql.Tx) error {
		checkpoint, err := s.readCheckpoint(ctx, tx)
		if err != nil || !checkpoint.Complete {
			return errors.Join(ErrRevisionStageConflict, err)
		}
		rows, err := tx.QueryContext(ctx, `
SELECT entry,coalesce(path,''),byte_length,coalesce(hash,''),coalesce(exclusion,'')
FROM revision_stage_files ORDER BY entry`)
		if err != nil {
			return err
		}
		defer rows.Close()
		var previous int64
		for rows.Next() {
			var file RevisionInventoryFile
			if err := rows.Scan(&file.Entry, &file.Path, &file.Bytes, &file.SHA256, &file.Exclusion); err != nil {
				return err
			}
			if file.Entry-1 != previous || file.Entry > checkpoint.CompletedFiles {
				return ErrRevisionStageConflict
			}
			if file.Path != "" {
				if err := s.authorize(ctx, file.Path); err != nil {
					return err
				}
			}
			if err := use(file); err != nil {
				return err
			}
			previous = file.Entry
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if previous != checkpoint.CompletedFiles {
			return ErrRevisionStageConflict
		}
		return nil
	})
}

package index

import (
	"context"
	"database/sql"
	"math"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/inventory"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/model"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/policy"
)

func (s *RevisionStage) captureResumeCheckpoint(ctx context.Context) (RevisionStageCheckpoint, error) {
	// Legacy drafts can lack Git OIDs for previously staged source. Keep
	// their deterministic batch replay and prove those bytes again.
	if s.captureBatchParts != maxRevisionBatchParts {
		return RevisionStageCheckpoint{}, nil
	}
	state, err := s.Checkpoint(ctx)
	if state.Batches >= math.MaxInt64-1 || state.CompletedFiles >= math.MaxInt64-1 {
		return RevisionStageCheckpoint{}, ErrRevisionStageConflict
	}
	return state, err
}

func (s *RevisionStage) readRevisionResumePage(ctx context.Context, state RevisionStageCheckpoint,
	entries []inventory.RevisionTreeEntry) (map[int64]RevisionStagePart, error) {
	through := state.CompletedFiles
	if state.NextOffset > 0 {
		through++
	}
	if len(entries) == 0 || entries[0].Sequence > through {
		return nil, nil
	}
	from := entries[0].Sequence
	through = min(through, entries[len(entries)-1].Sequence)
	saved := make(map[int64]RevisionStagePart, through-from+1)
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
SELECT f.entry,coalesce(f.path,''),f.byte_length,coalesce(f.hash,''),
       coalesce(f.exclusion,''),coalesce(o.object_id,'')
FROM revision_stage_files f LEFT JOIN revision_stage_origins o ON o.entry=f.entry
WHERE f.entry BETWEEN ? AND ?`, from, through)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var item RevisionStagePart
			if err := rows.Scan(&item.Entry, &item.Path, &item.FileSize, &item.FileSHA256, &item.Exclusion, &item.ObjectID); err != nil {
				return err
			}
			saved[item.Entry] = item
		}
		return rows.Err()
	})
	return saved, err
}

func matchRevisionResumeEntry(ctx context.Context, input RevisionCaptureInput, entry inventory.RevisionTreeEntry, saved RevisionStagePart) (RevisionStagePart, error) {
	boundary, err := revisionEntryBoundary(ctx, input, entry)
	if err != nil {
		return RevisionStagePart{}, err
	}
	if saved.Entry != entry.Sequence || saved.Path != boundary.Path || saved.FileSize != boundary.FileSize {
		return RevisionStagePart{}, ErrRevisionStageConflict
	}
	switch {
	case boundary.Exclusion != "":
		if boundary.Exclusion != saved.Exclusion {
			return RevisionStagePart{}, ErrRevisionStageConflict
		}
	case saved.Exclusion == "":
		if saved.ObjectID != entry.ObjectID || !model.ValidDigest(saved.FileSHA256) {
			return RevisionStagePart{}, ErrRevisionStageConflict
		}
	case saved.Exclusion != "binary" && saved.Exclusion != "content_policy":
		return RevisionStagePart{}, ErrRevisionStageConflict
	}
	return saved, nil
}

func captureUnfinishedRevisionEntry(ctx context.Context, input RevisionCaptureInput, scanner *policy.Scanner,
	entry inventory.RevisionTreeEntry, saved RevisionStagePart, offset int64, add func(RevisionStagePart) error) (RevisionStagePart, error) {
	if _, err := matchRevisionResumeEntry(ctx, input, entry, saved); err != nil {
		return RevisionStagePart{}, err
	}
	if saved.Exclusion != "" || offset >= saved.FileSize {
		return RevisionStagePart{}, ErrRevisionStageConflict
	}
	return captureRevisionEntry(ctx, input, scanner, entry, RevisionStagePart{}, func(part RevisionStagePart) error {
		if part.FileSHA256 != saved.FileSHA256 || part.ObjectID != saved.ObjectID {
			return ErrRevisionStageConflict
		}
		if part.Offset+int64(len(part.Data)) <= offset {
			return nil
		}
		if part.Offset < offset {
			return ErrRevisionStageConflict
		}
		return add(part)
	})
}

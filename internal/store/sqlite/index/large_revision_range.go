package index

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"unicode/utf8"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/model"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/policy"
)

const maxRevisionSourceRangeBytes = 128 << 10

type RevisionSourceRangeRequest struct {
	Path       string
	FileSHA256 string
	Start      int64
	End        int64
}

type RevisionSourceRange struct {
	Data       []byte
	ChunksRead int
	BytesRead  int64
}

// ReadSourceRange reads only intersecting chunks of a completed candidate,
// verifies each chunk and returns an exact UTF-8 range. The owner must still
// authenticate the staging database and generation before public use.
func (s *RevisionStage) ReadSourceRange(ctx context.Context, request RevisionSourceRangeRequest) (RevisionSourceRange, error) {
	if request.Start < 0 || request.End < request.Start || request.End-request.Start > maxRevisionSourceRangeBytes ||
		!model.ValidDigest(request.FileSHA256) {
		return RevisionSourceRange{}, ErrInvalidStore
	}
	if err := policy.CheckPath(request.Path); err != nil {
		return RevisionSourceRange{}, err
	}
	result := RevisionSourceRange{Data: make([]byte, 0, request.End-request.Start)}
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		checkpoint, err := s.readCheckpoint(ctx, tx)
		if err != nil {
			return err
		}
		if !checkpoint.Complete {
			return ErrRevisionStageConflict
		}
		if err := s.authorize(ctx, request.Path); err != nil {
			return err
		}
		var fileEntry, fileSize int64
		var fileHash string
		if err := tx.QueryRowContext(ctx, `
SELECT entry,byte_length,hash FROM revision_stage_files WHERE path=? AND exclusion IS NULL`, request.Path).Scan(
			&fileEntry, &fileSize, &fileHash); err != nil {
			return err
		}
		if fileEntry < 1 || fileEntry > checkpoint.CompletedFiles || fileHash != request.FileSHA256 || request.End > fileSize {
			return ErrRevisionStageConflict
		}
		origin, err := s.sourceOrigin(ctx, tx, fileEntry)
		if err != nil {
			return err
		}
		if origin != nil {
			err := s.withSourceOrigin(ctx, *origin, func(base *RevisionStage) error {
				from := request
				from.Path = origin.Path
				var err error
				result, err = base.ReadSourceRange(ctx, from)
				return err
			})
			if err != nil {
				return err
			}
			return s.authorize(ctx, request.Path)
		}
		if request.Start < request.End {
			if err := readRevisionSourceChunks(ctx, tx, fileEntry, fileSize, request, &result); err != nil {
				return err
			}
		}
		if !utf8.Valid(result.Data) {
			return policy.ErrInvalidText
		}
		return s.authorize(ctx, request.Path)
	})
	if err != nil {
		return RevisionSourceRange{}, err
	}
	return result, nil
}

func readRevisionSourceChunks(ctx context.Context, tx *sql.Tx, entry, fileSize int64, requested RevisionSourceRangeRequest,
	result *RevisionSourceRange) error {
	var firstOffset int64
	if err := tx.QueryRowContext(ctx, `
SELECT offset FROM revision_stage_chunks WHERE entry=? AND offset<=? ORDER BY offset DESC LIMIT 1`,
		entry, requested.Start).Scan(&firstOffset); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `
SELECT offset,body,sha256 FROM revision_stage_chunks WHERE entry=? AND offset>=? AND offset<? ORDER BY offset`,
		entry, firstOffset, requested.End)
	if err != nil {
		return err
	}
	defer rows.Close()
	cursor := firstOffset
	for rows.Next() {
		var offset int64
		var body []byte
		var hash string
		if err := rows.Scan(&offset, &body, &hash); err != nil {
			return err
		}
		if offset < 0 || offset != cursor || len(body) == 0 || len(body) > maxRevisionChunkBytes || int64(len(body)) > fileSize-offset {
			return ErrRevisionStageConflict
		}
		digest := sha256.Sum256(body)
		if subtle.ConstantTimeCompare([]byte(hash), []byte(hex.EncodeToString(digest[:]))) != 1 {
			return ErrRevisionStageConflict
		}
		cursor += int64(len(body))
		from, to := max(requested.Start, offset)-offset, min(requested.End, cursor)-offset
		if from >= to {
			return ErrRevisionStageConflict
		}
		result.Data = append(result.Data, body[from:to]...)
		result.ChunksRead++
		result.BytesRead += int64(len(body))
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if int64(len(result.Data)) != requested.End-requested.Start {
		return ErrRevisionStageConflict
	}
	return nil
}

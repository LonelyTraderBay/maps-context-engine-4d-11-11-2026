package index

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/model"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/policy"
)

type RevisionTextPosition struct {
	Path  string `json:"path"`
	Entry int64
	End   int64 `json:"end"`
}
type RevisionTextRequest struct {
	Query            string
	Limit, MaxChunks int
	After            *RevisionTextPosition
}
type RevisionTextHit struct {
	Path, SHA256 string
	Start, End   int64
}
type RevisionTextPage struct {
	Hits          []RevisionTextHit
	Next          *RevisionTextPosition
	BudgetReached bool
}

type revisionSearchFile struct {
	entry, size int64
	path, hash  string
}

// SearchRevisionText enumerates exact original UTF-8 substrings. Its cursor
// normally came from the caller's authenticated generation-bound cursor.
func (s *RevisionStage) SearchRevisionText(ctx context.Context, input RevisionTextRequest) (RevisionTextPage, error) {
	if input.Query == "" || len(input.Query) > maxRevisionTextQueryBytes || !utf8.ValidString(input.Query) ||
		strings.IndexByte(input.Query, 0) >= 0 || input.Limit < 1 || input.Limit > 100 || input.MaxChunks < 1 || input.MaxChunks > 4096 {
		return RevisionTextPage{}, ErrInvalidStore
	}
	after := RevisionTextPosition{}
	if input.After != nil {
		after = *input.After
		if after.End < 0 || policy.CheckPath(after.Path) != nil {
			return RevisionTextPage{}, ErrInvalidStore
		}
	}
	result := RevisionTextPage{Hits: make([]RevisionTextHit, 0, input.Limit)}
	const metadataBudget = 256
	visited := 0
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		state, err := s.readCheckpoint(ctx, tx)
		if err != nil || !state.Complete {
			return errors.Join(ErrRevisionStageConflict, err)
		}
		records, err := tx.QueryContext(ctx, `
SELECT entry,path,byte_length,hash FROM revision_stage_files
WHERE exclusion IS NULL AND path>=? ORDER BY path LIMIT ?`, after.Path, metadataBudget+1)
		if err != nil {
			return err
		}
		defer records.Close()
		files := make([]revisionSearchFile, 0, metadataBudget+1)
		for records.Next() {
			var file revisionSearchFile
			if err := records.Scan(&file.entry, &file.path, &file.size, &file.hash); err != nil {
				return err
			}
			if file.entry < 1 || file.entry > state.CompletedFiles || file.size < 0 || !model.ValidDigest(file.hash) {
				return ErrRevisionStageConflict
			}
			files = append(files, file)
		}
		if err := errors.Join(records.Err(), records.Close()); err != nil {
			return err
		}
		for i, file := range files {
			if i == metadataBudget {
				result.Next = &RevisionTextPosition{Path: file.path, Entry: file.entry}
				result.BudgetReached = true
				return nil
			}
			lower := int64(0)
			if file.path == after.Path {
				lower = after.End
			}
			if lower > file.size {
				return ErrRevisionStageConflict
			}
			if lower == file.size {
				continue
			}
			if err := s.authorize(ctx, file.path); err != nil {
				return err
			}
			if err := s.scanSearchFile(ctx, tx, file, lower, input, &visited, &result); err != nil {
				return err
			}
			if err := s.authorize(ctx, file.path); err != nil {
				return err
			}
			if result.Next != nil {
				return nil
			}
		}
		return nil
	})
	if err != nil {
		return RevisionTextPage{}, err
	}
	return result, nil
}

func (s *RevisionStage) scanSearchFile(ctx context.Context, tx *sql.Tx, file revisionSearchFile, lower int64, input RevisionTextRequest,
	visited *int, result *RevisionTextPage) error {
	origin, err := s.sourceOrigin(ctx, tx, file.entry)
	if err != nil {
		return err
	}
	if origin == nil {
		return scanRevisionTextFile(ctx, tx, file, file.entry, lower, input, visited, result)
	}
	return s.withSourceOrigin(ctx, *origin, func(base *RevisionStage) error {
		return base.transaction(ctx, func(source *sql.Tx) error {
			entry, err := base.verifiedOriginEntry(ctx, source, origin.Path, file.hash, file.size)
			if err != nil {
				return err
			}
			if err := scanRevisionTextFile(ctx, source, file, entry, lower, input, visited, result); err != nil {
				return err
			}
			return base.authorize(ctx, origin.Path)
		})
	})
}

func scanRevisionTextFile(ctx context.Context, tx *sql.Tx, file revisionSearchFile, physical, lower int64, input RevisionTextRequest,
	visited *int, result *RevisionTextPage) error {
	needle := []byte(input.Query)
	rewind := max(0, lower-int64(len(needle)-1))
	var first int64
	if err := tx.QueryRowContext(ctx, `
SELECT offset FROM revision_stage_chunks WHERE entry=? AND offset<=? ORDER BY offset DESC LIMIT 1`, physical, rewind).Scan(&first); err != nil {
		return errors.Join(ErrRevisionStageConflict, err)
	}
	rows, err := tx.QueryContext(ctx, `
SELECT offset,body,sha256 FROM revision_stage_chunks WHERE entry=? AND offset>=? ORDER BY offset`, physical, first)
	if err != nil {
		return err
	}
	defer rows.Close()
	nearest := first
	window := make([]byte, 0, len(needle)-1)
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return err
		}
		var offset int64
		var body []byte
		var digest string
		if err := rows.Scan(&offset, &body, &digest); err != nil {
			return err
		}
		if offset != nearest || offset > file.size || len(body) == 0 || len(body) > maxRevisionChunkBytes || int64(len(body)) > file.size-offset {
			return ErrRevisionStageConflict
		}
		sum := sha256.Sum256(body)
		if hex.EncodeToString(sum[:]) != digest {
			return ErrRevisionStageConflict
		}
		end := offset + int64(len(body))
		if end > lower {
			*visited++
		}
		base := offset - int64(len(window))
		window = append(window, body...)
		cursor := int(max(0, lower-base-int64(len(needle))+1))
		for cursor < len(window) {
			at := bytes.Index(window[cursor:], needle)
			if at < 0 {
				break
			}
			start := base + int64(cursor+at)
			finish := start + int64(len(needle))
			result.Hits = append(result.Hits, RevisionTextHit{file.path, file.hash, start, finish})
			if len(result.Hits) == input.Limit {
				result.Next = &RevisionTextPosition{Path: file.path, Entry: file.entry, End: finish}
				return nil
			}
			cursor += at + 1
		}
		lower = max(lower, end)
		if *visited >= input.MaxChunks {
			result.Next = &RevisionTextPosition{Path: file.path, Entry: file.entry, End: lower}
			result.BudgetReached = true
			return nil
		}
		keep := min(len(window), len(needle)-1)
		copy(window[:keep], window[len(window)-keep:])
		window = window[:keep]
		nearest = end
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if nearest != file.size {
		return ErrRevisionStageConflict
	}
	return nil
}

func (s *RevisionStage) RevisionTextPosition(ctx context.Context, entry, end int64) (position RevisionTextPosition, resultErr error) {
	if entry < 1 || end < 0 {
		return position, ErrInvalidStore
	}
	resultErr = s.transaction(ctx, func(tx *sql.Tx) error {
		var size int64
		err := tx.QueryRowContext(ctx, "SELECT path,byte_length FROM revision_stage_files WHERE entry=? AND exclusion IS NULL", entry).Scan(&position.Path, &size)
		if err != nil || end > size {
			return errors.Join(ErrRevisionStageConflict, err)
		}
		return s.authorize(ctx, position.Path)
	})
	if resultErr != nil {
		return RevisionTextPosition{}, resultErr
	}
	position.Entry, position.End = entry, end
	return position, nil
}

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

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/policy"
)

const maxRevisionTextQueryBytes = 512 * utf8.UTFMax

// stageRevisionText stores bounded FTS documents. Preceding bytes keep text
// spanning a chunk boundary together within the bounded query size. Readers
// still verify matches against the original ranges, not normalized FTS text.
func (s *RevisionStage) stageRevisionText(ctx context.Context, tx *sql.Tx, part RevisionStagePart) error {
	prefix := int(min(part.Offset, maxRevisionTextQueryBytes+utf8.UTFMax))
	document := make([]byte, prefix+len(part.Data))
	copy(document[prefix:], part.Data)
	if prefix != 0 {
		rows, err := tx.QueryContext(ctx, `
SELECT offset,body FROM revision_stage_chunks
WHERE entry=? AND offset<? ORDER BY offset DESC`, part.Entry, part.Offset)
		if err != nil {
			return err
		}
		fill := prefix
		cursor := part.Offset
		for fill != 0 && rows.Next() {
			var offset int64
			var data []byte
			if err := rows.Scan(&offset, &data); err != nil {
				_ = rows.Close()
				return err
			}
			if offset < 0 || cursor-offset != int64(len(data)) || len(data) == 0 || len(data) > maxRevisionChunkBytes {
				_ = rows.Close()
				return ErrRevisionStageConflict
			}
			n := min(fill, len(data))
			copy(document[fill-n:fill], data[len(data)-n:])
			fill -= n
			cursor = offset
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if fill != 0 {
			return ErrRevisionStageConflict
		}
	}
	if part.Offset > int64(prefix) {
		for len(document) != 0 && !utf8.RuneStart(document[0]) {
			document = document[1:]
		}
	}
	for trimmed := 0; len(document) != 0 && !utf8.Valid(document); trimmed++ {
		// An unfinished source chunk can end inside one UTF-8 rune.
		if trimmed == utf8.UTFMax-1 || part.Offset+int64(len(part.Data)) == part.FileSize {
			return policy.ErrInvalidText
		}
		document = document[:len(document)-1]
	}
	if bytes.IndexByte(document, 0) >= 0 {
		return policy.ErrInvalidText
	}
	if len(document) == 0 {
		return nil
	}
	if s.hasFTSDocs {
		row, err := tx.ExecContext(ctx, "INSERT INTO revision_stage_fts_docs(entry) VALUES(?)", part.Entry)
		if err != nil {
			return err
		}
		id, err := row.LastInsertId()
		if err != nil || id < 1 {
			return errors.Join(ErrRevisionStageConflict, err)
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO revision_stage_fts(rowid,entry,body) VALUES(?,?,?)", id, part.Entry, string(document))
		return err
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO revision_stage_fts(entry,body) VALUES(?,?)",
		part.Entry, string(document))
	return err
}

func verifyRevisionStageFile(ctx context.Context, tx *sql.Tx, part RevisionStagePart) error {
	rows, err := tx.QueryContext(ctx, "SELECT offset,body FROM revision_stage_chunks WHERE entry=? ORDER BY offset", part.Entry)
	if err != nil {
		return err
	}
	defer rows.Close()
	hash := sha256.New()
	var offset int64
	for rows.Next() {
		var start int64
		var body []byte
		if err := rows.Scan(&start, &body); err != nil {
			return err
		}
		if start != offset || len(body) == 0 || len(body) > maxRevisionChunkBytes || int64(len(body)) > part.FileSize-offset {
			return ErrRevisionStageConflict
		}
		_, _ = hash.Write(body)
		offset += int64(len(body))
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if offset != part.FileSize || hex.EncodeToString(hash.Sum(nil)) != part.FileSHA256 {
		return ErrRevisionStageConflict
	}
	return nil
}

// FindTextInFile returns the first exact byte offset or -1 if absent.
// It checks the original source ranges of a completed staging file and
// is suitable for verifying an individual FTS candidate.
func (s *RevisionStage) FindTextInFile(ctx context.Context, path, query string) (int64, error) {
	if query == "" || len(query) > maxRevisionTextQueryBytes || !utf8.ValidString(query) || strings.IndexByte(query, 0) >= 0 {
		return -1, ErrInvalidStore
	}
	if err := policy.CheckPath(path); err != nil {
		return -1, err
	}
	found := int64(-1)
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		if _, err := s.readCheckpoint(ctx, tx); err != nil {
			return err
		}
		if err := s.authorize(ctx, path); err != nil {
			return err
		}
		if s.hasOrigins {
			var file revisionSearchFile
			file.path = path
			err := tx.QueryRowContext(ctx, "SELECT entry,byte_length,hash FROM revision_stage_files WHERE path=? AND exclusion IS NULL", path).
				Scan(&file.entry, &file.size, &file.hash)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			origin, err := s.sourceOrigin(ctx, tx, file.entry)
			if err != nil {
				return err
			}
			if origin != nil {
				return s.withSourceOrigin(ctx, *origin, func(base *RevisionStage) error {
					var err error
					found, err = base.FindTextInFile(ctx, origin.Path, query)
					return errors.Join(err, s.authorize(ctx, path))
				})
			}
		}
		rows, err := tx.QueryContext(ctx, `
SELECT c.offset,c.body FROM revision_stage_chunks c
JOIN revision_stage_files f ON f.entry=c.entry
JOIN revision_stage_state s ON s.singleton=1 AND f.entry<=s.completed_files
WHERE f.path=? ORDER BY c.offset`, path)
		if err != nil {
			return err
		}
		defer rows.Close()

		window := make([]byte, 0, len(query)-1)
		needle := []byte(query)
		var cursor int64
		for rows.Next() {
			var offset int64
			var body []byte
			if err := rows.Scan(&offset, &body); err != nil {
				return err
			}
			if offset != cursor || len(body) == 0 || len(body) > maxRevisionChunkBytes {
				return ErrRevisionStageConflict
			}
			overlap := len(window)
			window = append(window, body...)
			if at := bytes.Index(window, needle); at >= 0 {
				found = offset - int64(overlap) + int64(at)
				break
			}
			keep := min(len(query)-1, len(window))
			copy(window[:keep], window[len(window)-keep:])
			window = window[:keep]
			cursor += int64(len(body))
		}
		if err := rows.Err(); err != nil {
			return err
		}
		return s.authorize(ctx, path)
	})
	if err != nil {
		return -1, err
	}
	return found, nil
}

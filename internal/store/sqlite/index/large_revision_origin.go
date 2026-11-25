package index

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/inventory"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/model"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/policy"
)

const revisionOriginSchema = `
CREATE TABLE IF NOT EXISTS revision_stage_origins(
    entry INTEGER PRIMARY KEY REFERENCES revision_stage_files(entry),
    object_id TEXT NOT NULL CHECK(length(object_id)=40),
    origin_binding TEXT CHECK(length(origin_binding)=64),
    origin_path TEXT,
    CHECK((origin_binding IS NULL)=(origin_path IS NULL))
) STRICT;
CREATE INDEX IF NOT EXISTS revision_stage_origin_object ON revision_stage_origins(object_id,entry);
CREATE INDEX IF NOT EXISTS revision_stage_origin_membership ON revision_stage_origins(origin_binding,origin_path)
WHERE origin_binding IS NOT NULL;`

type RevisionSourceOrigin struct {
	Binding, Path string
}

type RevisionOriginReader func(context.Context, string, func(*RevisionStage) error) error

// SetRevisionOriginReader installs the owner's authorized origin resolver
// before the stage is used. The caller retains the enclosing scope lease.
func (s *RevisionStage) SetRevisionOriginReader(verify RevisionOriginReader) { s.origins = verify }

func validRevisionObjectID(value string) bool {
	if len(value) != 40 || value != strings.ToLower(value) {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func (s *RevisionStage) stageOriginMembership(ctx context.Context, tx *sql.Tx, state *RevisionStageCheckpoint, parts []RevisionStagePart) error {
	if state.NextOffset != 0 {
		return ErrRevisionStageConflict
	}
	files := make([]any, 0, 5*len(parts))
	origins := make([]any, 0, 4*len(parts))
	for i, part := range parts {
		if part.Entry-1 != state.CompletedFiles+int64(i) {
			return ErrRevisionStageConflict
		}
		if err := s.authorize(ctx, part.Path); err != nil {
			return err
		}
		files = append(files, part.Entry, part.Path, strings.ToUpper(part.Path), part.FileSize, part.FileSHA256)
		origins = append(origins, part.Entry, part.ObjectID, part.Origin.Binding, part.Origin.Path)
	}
	const fileRow = "(?,?,?,?,?,NULL)"
	const originRow = "(?,?,?,?)"
	if _, err := tx.ExecContext(ctx, "INSERT INTO revision_stage_files VALUES "+strings.Repeat(fileRow+",", len(parts)-1)+fileRow, files...); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO revision_stage_origins VALUES "+strings.Repeat(originRow+",", len(parts)-1)+originRow, origins...); err != nil {
		return err
	}
	state.CompletedFiles += int64(len(parts))
	return nil
}

func (s *RevisionStage) verifyRevisionOrigins(ctx context.Context, parts []RevisionStagePart) error {
	byBinding := make(map[string][]RevisionStagePart)
	for _, part := range parts {
		if part.Origin != nil {
			byBinding[part.Origin.Binding] = append(byBinding[part.Origin.Binding], part)
		}
	}
	for binding, related := range byBinding {
		if err := s.withSourceOrigin(ctx, RevisionSourceOrigin{Binding: binding}, func(base *RevisionStage) error {
			return base.transaction(ctx, func(db *sql.Tx) error {
				args := make([]any, 0, 3*len(related))
				for _, part := range related {
					if err := base.authorize(ctx, part.Origin.Path); err != nil {
						return err
					}
					args = append(args, part.Origin.Path, part.FileSHA256, part.FileSize)
				}
				values := strings.Repeat("(?,?,?),", len(related)-1) + "(?,?,?)"
				query := "WITH wanted(path,hash,size) AS (VALUES " + values + `)
SELECT count(*) FROM wanted w JOIN revision_stage_files f
ON f.path=w.path AND f.hash=w.hash AND f.byte_length=w.size
WHERE f.exclusion IS NULL`
				if base.hasOrigins {
					query += " AND NOT EXISTS(SELECT 1 FROM revision_stage_origins o WHERE o.entry=f.entry AND o.origin_binding IS NOT NULL)"
				}
				var verified int
				if err := db.QueryRowContext(ctx, query, args...).Scan(&verified); err != nil || verified != len(related) {
					return errors.Join(ErrRevisionStageConflict, err)
				}
				return nil
			})
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s *RevisionStage) sourceOrigin(ctx context.Context, tx *sql.Tx, entry int64) (*RevisionSourceOrigin, error) {
	if !s.hasOrigins {
		return nil, nil
	}
	var binding, path sql.NullString
	err := tx.QueryRowContext(ctx, "SELECT origin_binding,origin_path FROM revision_stage_origins WHERE entry=?", entry).Scan(&binding, &path)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !binding.Valid && !path.Valid {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s.decodeRevisionOrigin(binding, path)
}

func (s *RevisionStage) decodeRevisionOrigin(binding, path sql.NullString) (*RevisionSourceOrigin, error) {
	if !binding.Valid && !path.Valid {
		return nil, nil
	}
	if !binding.Valid || !path.Valid || !model.ValidDigest(binding.String) || binding.String == s.binding || policy.CheckPath(path.String) != nil {
		return nil, ErrRevisionStageConflict
	}
	return &RevisionSourceOrigin{Binding: binding.String, Path: path.String}, nil
}

// ReusableRevisionSources proves unchanged Git identity for one inventory
// page and flattens prior links to the owners of physical chunks.
func (s *RevisionStage) ReusableRevisionSources(ctx context.Context, entries []inventory.RevisionTreeEntry) (map[int64]RevisionStagePart, error) {
	if len(entries) > revisionInventoryPage {
		return nil, ErrInvalidStore
	}
	if len(entries) == 0 || !s.hasOrigins {
		return nil, nil
	}
	matches := make(map[int64]RevisionStagePart, len(entries))
	args := make([]any, 0, 4*len(entries))
	for _, entry := range entries {
		if entry.Sequence < 1 || !validRevisionObjectID(entry.ObjectID) || entry.Size < 0 || policy.CheckPath(entry.Path) != nil {
			return nil, ErrInvalidStore
		}
		if err := s.authorize(ctx, entry.Path); err != nil {
			return nil, err
		}
		args = append(args, entry.Sequence, entry.Path, entry.Size, entry.ObjectID)
	}
	values := strings.Repeat("(?,?,?,?),", len(entries)-1) + "(?,?,?,?)"
	query := "WITH incoming(seq,path,size,oid) AS (VALUES " + values + `)
SELECT i.seq,i.path,i.size,i.oid,f.path,f.hash,o.origin_binding,o.origin_path
FROM incoming i
JOIN revision_stage_files f ON f.entry=COALESCE(
  (SELECT a.entry FROM revision_stage_files a JOIN revision_stage_origins ao ON ao.entry=a.entry
   WHERE a.path=i.path AND a.exclusion IS NULL AND a.byte_length=i.size AND ao.object_id=i.oid),
  (SELECT b.entry FROM revision_stage_origins bo JOIN revision_stage_files b ON b.entry=bo.entry
   WHERE bo.object_id=i.oid AND b.byte_length=i.size AND b.exclusion IS NULL ORDER BY bo.entry LIMIT 1))
JOIN revision_stage_origins o ON o.entry=f.entry`
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		state, err := s.readCheckpoint(ctx, tx)
		if err != nil || !state.Complete {
			return errors.Join(ErrRevisionStageConflict, err)
		}
		rows, err := tx.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var sourcePath string
			var part RevisionStagePart
			var originBinding, originPath sql.NullString
			if err := rows.Scan(&part.Entry, &part.Path, &part.FileSize, &part.ObjectID, &sourcePath, &part.FileSHA256, &originBinding, &originPath); err != nil {
				return err
			}
			if err := s.authorize(ctx, sourcePath); err != nil {
				return err
			}
			part.Origin, err = s.decodeRevisionOrigin(originBinding, originPath)
			if err != nil {
				return err
			}
			if part.Origin == nil {
				part.Origin = &RevisionSourceOrigin{Binding: s.binding, Path: sourcePath}
			}
			matches[part.Entry] = part
		}
		return errors.Join(rows.Err(), rows.Close())
	})
	if err != nil {
		return nil, err
	}
	return matches, nil
}

func (s *RevisionStage) withSourceOrigin(ctx context.Context, origin RevisionSourceOrigin, use func(*RevisionStage) error) error {
	if s.origins == nil || origin.Binding == s.binding {
		return ErrRevisionStageConflict
	}
	return s.origins(ctx, origin.Binding, func(base *RevisionStage) error {
		if base == nil || base.binding != origin.Binding {
			return ErrRevisionStageConflict
		}
		return use(base)
	})
}

func (s *RevisionStage) verifiedOriginEntry(ctx context.Context, tx *sql.Tx, path, hash string, size int64) (int64, error) {
	if err := s.authorize(ctx, path); err != nil {
		return 0, err
	}
	var entry int64
	err := tx.QueryRowContext(ctx, "SELECT entry FROM revision_stage_files WHERE path=? AND exclusion IS NULL AND hash=? AND byte_length=?", path, hash, size).Scan(&entry)
	if err != nil {
		return 0, errors.Join(ErrRevisionStageConflict, err)
	}
	link, err := s.sourceOrigin(ctx, tx, entry)
	if err != nil || link != nil {
		return 0, errors.Join(ErrRevisionStageConflict, err)
	}
	return entry, nil
}

type RevisionStorageStats struct {
	PhysicalSourceBytes, FTSDocuments, ReusedFiles int64
}

// RevisionStorageStats measures only this completed generation's rows.
// Borrowed physical data remains in the earlier independently sealed owner.
func (s *RevisionStage) RevisionStorageStats(ctx context.Context) (stats RevisionStorageStats, resultErr error) {
	resultErr = s.transaction(ctx, func(tx *sql.Tx) error {
		cp, err := s.readCheckpoint(ctx, tx)
		if err != nil || !cp.Complete {
			return errors.Join(ErrRevisionStageConflict, err)
		}
		if err := tx.QueryRowContext(ctx, "SELECT coalesce(sum(length(body)),0) FROM revision_stage_chunks").Scan(&stats.PhysicalSourceBytes); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM revision_stage_fts").Scan(&stats.FTSDocuments); err != nil {
			return err
		}
		if !s.hasOrigins {
			return nil
		}
		return tx.QueryRowContext(ctx, "SELECT count(*) FROM revision_stage_origins WHERE origin_binding IS NOT NULL").Scan(&stats.ReusedFiles)
	})
	if resultErr != nil {
		return RevisionStorageStats{}, resultErr
	}
	return stats, nil
}

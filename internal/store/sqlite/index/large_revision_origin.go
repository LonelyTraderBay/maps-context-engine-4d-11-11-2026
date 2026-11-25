package index

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"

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

func (s *RevisionStage) storeRevisionOrigin(ctx context.Context, tx *sql.Tx, part RevisionStagePart) error {
	var binding, path any
	if part.Origin != nil {
		if part.Origin.Binding == s.binding {
			return ErrRevisionStageConflict
		}
		if err := s.withSourceOrigin(ctx, *part.Origin, func(base *RevisionStage) error {
			return base.transaction(ctx, func(db *sql.Tx) error {
				_, err := base.verifiedOriginEntry(ctx, db, part.Origin.Path, part.FileSHA256, part.FileSize)
				return err
			})
		}); err != nil {
			return err
		}
		binding, path = part.Origin.Binding, part.Origin.Path
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO revision_stage_origins VALUES(?,?,?,?)", part.Entry, part.ObjectID, binding, path)
	return err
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
	if !binding.Valid || !path.Valid || !model.ValidDigest(binding.String) || binding.String == s.binding || policy.CheckPath(path.String) != nil {
		return nil, ErrRevisionStageConflict
	}
	return &RevisionSourceOrigin{Binding: binding.String, Path: path.String}, nil
}

// ReusableRevisionSource proves unchanged Git object identity and flattens
// any prior origin to the generation that owns the physical chunks.
func (s *RevisionStage) ReusableRevisionSource(ctx context.Context, path, object string, size int64) (out RevisionStagePart, found bool, err error) {
	if !validRevisionObjectID(object) || size < 0 || policy.CheckPath(path) != nil {
		return out, false, ErrInvalidStore
	}
	if !s.hasOrigins {
		return out, false, nil
	}
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		state, err := s.readCheckpoint(ctx, tx)
		if err != nil || !state.Complete {
			return errors.Join(ErrRevisionStageConflict, err)
		}
		if err := s.authorize(ctx, path); err != nil {
			return err
		}
		var entry int64
		var sourcePath string
		err = tx.QueryRowContext(ctx, `
SELECT f.entry,f.path,f.hash FROM revision_stage_files f JOIN revision_stage_origins o ON o.entry=f.entry
WHERE f.path=? AND f.exclusion IS NULL AND f.byte_length=? AND o.object_id=?`, path, size, object).Scan(&entry, &sourcePath, &out.FileSHA256)
		if errors.Is(err, sql.ErrNoRows) {
			err = tx.QueryRowContext(ctx, `
SELECT f.entry,f.path,f.hash FROM revision_stage_origins o JOIN revision_stage_files f ON f.entry=o.entry
WHERE o.object_id=? AND f.byte_length=? AND f.exclusion IS NULL ORDER BY o.entry LIMIT 1`, object, size).Scan(&entry, &sourcePath, &out.FileSHA256)
		}
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := s.authorize(ctx, sourcePath); err != nil {
			return err
		}
		origin, err := s.sourceOrigin(ctx, tx, entry)
		if err != nil {
			return err
		}
		if origin == nil {
			origin = &RevisionSourceOrigin{Binding: s.binding, Path: sourcePath}
		}
		out.Path, out.FileSize, out.ObjectID, out.Origin = path, size, object, origin
		found = true
		return s.authorize(ctx, path)
	})
	if err != nil {
		return RevisionStagePart{}, false, err
	}
	return out, found, nil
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

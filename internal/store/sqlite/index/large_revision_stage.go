package index

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"strings"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/model"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/policy"
)

var ErrRevisionStageConflict = errors.New("revision staging identity or checkpoint conflicts")

const (
	maxRevisionBatchParts = 256
	maxRevisionBatchBytes = 16 << 20
	maxRevisionChunkBytes = 1 << 20
)

const revisionStageSchema = `
CREATE TABLE revision_stage_state (
	singleton INTEGER PRIMARY KEY CHECK(singleton=1),
	schema_version INTEGER NOT NULL CHECK(schema_version=1),
	binding TEXT NOT NULL CHECK(length(binding)=64),
	batches INTEGER NOT NULL,
	completed_files INTEGER NOT NULL,
	next_offset INTEGER NOT NULL,
	complete INTEGER NOT NULL CHECK(complete IN (0,1))
) STRICT;
CREATE TABLE revision_stage_batches (
	number INTEGER PRIMARY KEY,
	digest TEXT NOT NULL CHECK(length(digest)=64)
) STRICT;
CREATE TABLE revision_stage_batch_options (
	singleton INTEGER PRIMARY KEY CHECK(singleton=1),
	max_parts INTEGER NOT NULL CHECK(max_parts=256)
) STRICT;
INSERT INTO revision_stage_batch_options VALUES(1,256);
CREATE TABLE revision_stage_files (
	entry INTEGER PRIMARY KEY,
	path TEXT UNIQUE,
	path_key TEXT UNIQUE,
	byte_length INTEGER NOT NULL,
	hash TEXT CHECK(length(hash)=64),
	exclusion TEXT,
	CHECK((exclusion IS NULL AND hash IS NOT NULL AND path IS NOT NULL) OR
	      (exclusion IS NOT NULL AND hash IS NULL))
) STRICT;
CREATE TABLE revision_stage_chunks (
	entry INTEGER NOT NULL REFERENCES revision_stage_files(entry),
	offset INTEGER NOT NULL,
	body BLOB NOT NULL,
	sha256 TEXT NOT NULL CHECK(length(sha256)=64),
	PRIMARY KEY(entry, offset)
) STRICT;
CREATE VIRTUAL TABLE revision_stage_fts USING fts5(entry UNINDEXED, body, tokenize='unicode61');
CREATE TABLE revision_stage_fts_docs (
	document INTEGER PRIMARY KEY,
	entry INTEGER NOT NULL REFERENCES revision_stage_files(entry)
) STRICT;
`

// RevisionStage borrows a single writer from the owner of a private staging
// database. It does not open paths, publish data, or grant read access.
type RevisionStage struct {
	db                *sql.DB
	binding           string
	sealed            bool
	hasOrigins        bool
	hasFTSDocs        bool
	captureBatchParts int
	origins           RevisionOriginReader
	authorize         func(context.Context, string) error
}

type RevisionStageCheckpoint struct {
	Batches        int64
	CompletedFiles int64
	NextOffset     int64
	Complete       bool
}

// RevisionStagePart describes a range of an authorized, prevalidated file.
// The caller verifies the complete blob against its Git identity and policy
// before staging its first range, and binds all parts to that capture.
type RevisionStagePart struct {
	Entry      int64
	Path       string
	FileSize   int64
	FileSHA256 string
	Offset     int64
	Data       []byte
	Exclusion  string
	ObjectID   string                `json:"ObjectID,omitempty"`
	Origin     *RevisionSourceOrigin `json:"Origin,omitempty"`
}

type RevisionStageBatch struct {
	Number   int64
	Parts    []RevisionStagePart
	Complete bool
}

// OpenRevisionStage creates a journal only in an empty database. The binding
// digest belongs to the caller's worktree, revision and policy identity.
func OpenRevisionStage(ctx context.Context, db *sql.DB, binding string, authorize func(context.Context, string) error) (*RevisionStage, error) {
	if ctx == nil || authorize == nil || !withinPoolLimit(db, 1) || !model.ValidDigest(binding) {
		return nil, ErrInvalidStore
	}
	if err := authorize(ctx, ""); err != nil {
		return nil, err
	}
	s := &RevisionStage{db: db, binding: binding, authorize: authorize, hasOrigins: true}
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		var exists, objectCount int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE name='revision_stage_state' AND type='table'").Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&objectCount); err != nil {
				return err
			}
			if objectCount != 0 {
				return ErrRevisionStageConflict
			}
			if _, err := tx.ExecContext(ctx, revisionStageSchema); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO revision_stage_state VALUES(1, 1, ?, 0, 0, 0, 0)", binding); err != nil {
				return err
			}
		}
		if _, err := s.readCheckpoint(ctx, tx); err != nil {
			return err
		}
		if err := s.readRevisionFTSCapability(ctx, tx); err != nil {
			return err
		}
		s.captureBatchParts = 96
		var optionsExist bool
		err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='revision_stage_batch_options' AND type='table')").Scan(&optionsExist)
		if err != nil {
			return err
		}
		if optionsExist {
			if err := tx.QueryRowContext(ctx, "SELECT max_parts FROM revision_stage_batch_options WHERE singleton=1").Scan(&s.captureBatchParts); err != nil {
				return errors.Join(ErrRevisionStageConflict, err)
			}
			if s.captureBatchParts != maxRevisionBatchParts {
				return ErrRevisionStageConflict
			}
		}
		_, err = tx.ExecContext(ctx, revisionOriginSchema)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s, nil
}

// OpenSealedRevisionStage borrows an authenticated read-only pool of a
// completed, checkpointed revision database. It never initializes a file.
func OpenSealedRevisionStage(ctx context.Context, db *sql.DB, binding string, authorize func(context.Context, string) error) (*RevisionStage, error) {
	if ctx == nil || authorize == nil || !withinPoolLimit(db, 1) || !model.ValidDigest(binding) {
		return nil, ErrInvalidStore
	}
	s := &RevisionStage{db: db, binding: binding, authorize: authorize, sealed: true}
	var state RevisionStageCheckpoint
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		var count int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE type='table' AND name='revision_stage_origins'").Scan(&count); err != nil {
			return err
		}
		s.hasOrigins = count == 1
		if err := s.readRevisionFTSCapability(ctx, tx); err != nil {
			return err
		}
		var err error
		state, err = s.readCheckpoint(ctx, tx)
		return err
	})
	if err != nil {
		return nil, err
	}
	if !state.Complete {
		return nil, ErrRevisionStageConflict
	}
	return s, nil
}

func (s *RevisionStage) readRevisionFTSCapability(ctx context.Context, tx *sql.Tx) error {
	return tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='revision_stage_fts_docs')").Scan(&s.hasFTSDocs)
}

func (s *RevisionStage) Checkpoint(ctx context.Context) (RevisionStageCheckpoint, error) {
	var state RevisionStageCheckpoint
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		var err error
		state, err = s.readCheckpoint(ctx, tx)
		return err
	})
	return state, err
}

func (s *RevisionStage) readCheckpoint(ctx context.Context, tx *sql.Tx) (RevisionStageCheckpoint, error) {
	var got RevisionStageCheckpoint
	var binding string
	var version int
	err := tx.QueryRowContext(ctx, `
SELECT schema_version,binding,batches,completed_files,next_offset,complete FROM revision_stage_state WHERE singleton=1`).Scan(
		&version, &binding, &got.Batches, &got.CompletedFiles, &got.NextOffset, &got.Complete)
	if err != nil {
		return RevisionStageCheckpoint{}, err
	}
	if version != 1 || binding != s.binding || got.Batches < 0 || got.CompletedFiles < 0 || got.NextOffset < 0 || got.Complete && got.NextOffset != 0 {
		return RevisionStageCheckpoint{}, ErrRevisionStageConflict
	}
	return got, nil
}

// CommitBatch advances the checkpoint in the same transaction as source
// ranges. A replay is accepted only for the identical batch digest.
func (s *RevisionStage) CommitBatch(ctx context.Context, batch RevisionStageBatch) error {
	if s == nil || s.sealed {
		return ErrInvalidStore
	}
	digest, err := revisionBatchDigest(batch)
	if err != nil {
		return err
	}
	return s.transaction(ctx, func(tx *sql.Tx) error {
		state, err := s.readCheckpoint(ctx, tx)
		if err != nil {
			return err
		}
		if batch.Number <= state.Batches {
			var observed string
			if err := tx.QueryRowContext(ctx, "SELECT digest FROM revision_stage_batches WHERE number=?", batch.Number).Scan(&observed); err != nil {
				return err
			}
			if observed != digest {
				return ErrRevisionStageConflict
			}
			return nil
		}
		if state.Complete || batch.Number-1 != state.Batches {
			return ErrRevisionStageConflict
		}
		if err := s.verifyRevisionOrigins(ctx, batch.Parts); err != nil {
			return err
		}
		for begin := 0; begin < len(batch.Parts); {
			part := batch.Parts[begin]
			if part.Origin == nil {
				if err := s.stagePart(ctx, tx, &state, part); err != nil {
					return err
				}
				begin++
				continue
			}
			end := begin + 1
			for end < len(batch.Parts) && end-begin < revisionInventoryPage && batch.Parts[end].Origin != nil {
				end++
			}
			if err := s.stageOriginMembership(ctx, tx, &state, batch.Parts[begin:end]); err != nil {
				return err
			}
			begin = end
		}
		if batch.Complete && state.NextOffset != 0 {
			return ErrRevisionStageConflict
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO revision_stage_batches VALUES(?,?)", batch.Number, digest); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `
UPDATE revision_stage_state SET batches=?,completed_files=?,next_offset=?,complete=? WHERE singleton=1`,
			batch.Number, state.CompletedFiles, state.NextOffset, batch.Complete)
		return err
	})
}

func (s *RevisionStage) stagePart(ctx context.Context, tx *sql.Tx, state *RevisionStageCheckpoint, part RevisionStagePart) error {
	if part.Entry-1 != state.CompletedFiles || part.Offset != state.NextOffset {
		return ErrRevisionStageConflict
	}
	if err := s.authorize(ctx, part.Path); err != nil {
		return err
	}
	if part.Exclusion != "" {
		var path, key any
		if part.Path != "" {
			path, key = part.Path, strings.ToUpper(part.Path)
		}
		_, err := tx.ExecContext(ctx, "INSERT INTO revision_stage_files VALUES(?,?,?,?,NULL,?)",
			part.Entry, path, key, part.FileSize, part.Exclusion)
		if err != nil {
			return err
		}
		state.CompletedFiles++
		return nil
	}
	if part.Offset == 0 {
		_, err := tx.ExecContext(ctx, "INSERT INTO revision_stage_files VALUES(?,?,?,?,?,NULL)",
			part.Entry, part.Path, strings.ToUpper(part.Path), part.FileSize, part.FileSHA256)
		if err != nil {
			return err
		}
	} else {
		var path, hash string
		var size int64
		err := tx.QueryRowContext(ctx, "SELECT path,byte_length,hash FROM revision_stage_files WHERE entry=?", part.Entry).Scan(&path, &size, &hash)
		if err != nil {
			return err
		}
		if path != part.Path || hash != part.FileSHA256 || size != part.FileSize {
			return ErrRevisionStageConflict
		}
	}
	if part.Offset == 0 && part.ObjectID != "" {
		if _, err := tx.ExecContext(ctx, "INSERT INTO revision_stage_origins(entry,object_id) VALUES(?,?)", part.Entry, part.ObjectID); err != nil {
			return err
		}
	}
	if len(part.Data) != 0 {
		hash := sha256.Sum256(part.Data)
		if _, err := tx.ExecContext(ctx, "INSERT INTO revision_stage_chunks VALUES(?,?,?,?)",
			part.Entry, part.Offset, part.Data, hex.EncodeToString(hash[:])); err != nil {
			return err
		}
		if err := s.stageRevisionText(ctx, tx, part); err != nil {
			return err
		}
	}
	state.NextOffset += int64(len(part.Data))
	if state.NextOffset == part.FileSize {
		if err := verifyRevisionStageFile(ctx, tx, part); err != nil {
			return err
		}
		state.NextOffset = 0
		state.CompletedFiles++
	}
	return nil
}

func revisionBatchDigest(batch RevisionStageBatch) (string, error) {
	if batch.Number < 1 || batch.Number == math.MaxInt64 || len(batch.Parts) > maxRevisionBatchParts || len(batch.Parts) == 0 && !batch.Complete {
		return "", ErrInvalidStore
	}
	digest := sha256.New()
	encoder := json.NewEncoder(digest)
	if err := encoder.Encode(batch.Complete); err != nil {
		return "", err
	}
	bytes := 0
	for _, part := range batch.Parts {
		if err := validateRevisionStagePart(part); err != nil {
			return "", err
		}
		if len(part.Data) > maxRevisionChunkBytes || len(part.Data)+len(part.Path) > maxRevisionBatchBytes-bytes {
			return "", ErrCaptureLimit
		}
		bytes += len(part.Data) + len(part.Path)
		// A physical part is already pinned by its SHA-256 and bytes.
		// Keep its old digest so drafts created before object metadata
		// was recorded can still resume. Origin references pin the OID.
		if part.Origin == nil {
			part.ObjectID = ""
		}
		if err := encoder.Encode(part); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

func validateRevisionStagePart(part RevisionStagePart) error {
	if part.Entry < 1 || part.FileSize < 0 || part.Offset < 0 || part.Offset > part.FileSize || int64(len(part.Data)) > part.FileSize-part.Offset {
		return ErrInvalidStore
	}
	if part.Exclusion == "" {
		if part.ObjectID != "" && !validRevisionObjectID(part.ObjectID) {
			return ErrInvalidStore
		}
		if part.Origin != nil {
			if part.Offset != 0 || len(part.Data) != 0 || !model.ValidDigest(part.FileSHA256) || part.ObjectID == "" ||
				!model.ValidDigest(part.Origin.Binding) || policy.CheckPath(part.Origin.Path) != nil {
				return ErrInvalidStore
			}
			return policy.CheckPath(part.Path)
		}
		if !model.ValidDigest(part.FileSHA256) || part.FileSize != 0 && len(part.Data) == 0 {
			return ErrInvalidStore
		}
		return policy.CheckPath(part.Path)
	}
	if part.Offset != 0 || len(part.Data) != 0 || part.FileSHA256 != "" || part.ObjectID != "" || part.Origin != nil {
		return ErrInvalidStore
	}
	switch part.Exclusion {
	case "path_policy":
		if part.Path == "" && part.FileSize == 0 {
			return nil
		}
	case "content_policy", "binary", "unsupported", "missing":
		return policy.CheckPath(part.Path)
	}
	return ErrInvalidStore
}

func (s *RevisionStage) transaction(ctx context.Context, run func(*sql.Tx) error) (resultErr error) {
	if s == nil || ctx == nil || s.authorize == nil || !withinPoolLimit(s.db, 1) {
		return ErrInvalidStore
	}
	if err := s.authorize(ctx, ""); err != nil {
		return err
	}
	conn, err := borrowConfigured(ctx, s.db, s.sealed)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, releaseConfigured(ctx, conn, s.sealed)) }()
	var journal string
	if err := conn.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journal); err != nil {
		return err
	}
	if s.sealed && journal != "delete" || !s.sealed && journal != "wal" {
		return ErrInvalidStore
	}
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: s.sealed})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := run(tx); err != nil {
		return err
	}
	if err := s.authorize(ctx, ""); err != nil {
		return err
	}
	return tx.Commit()
}

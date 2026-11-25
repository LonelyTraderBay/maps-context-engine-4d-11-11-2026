package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"os"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/model"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/paths"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/store/sqlite/index"
	"modernc.org/sqlite/vfs"
)

const windowsRevisionDatabase = "revision.sqlite"
const windowsRevisionProof = "revision.proof"

type windowsRevisionDatabaseProof struct {
	binding string
	size    int64
	root    string
}

type windowsSealedRevision struct {
	*index.RevisionStage
	disk  *revisionVerifiedReader
	close func() error
}

// Both handles are held read-only through the VFS's lifetime. SQLite receives
// only authenticated pages and has no filesystem path for opening a journal.
func openWindowsSealedRevisionDatabase(ctx context.Context, root *paths.Root, proof windowsRevisionDatabaseProof,
	checkFile func(*os.File) error, checkScope func(context.Context, string) error,
) (_ *windowsSealedRevision, resultErr error) {
	if ctx == nil || root == nil || checkFile == nil || checkScope == nil ||
		!model.ValidDigest(proof.binding) || !model.ValidDigest(proof.root) {
		return nil, ErrProfileInput
	}
	layout, err := newRevisionProofLayout(proof.size)
	if err != nil {
		return nil, err
	}
	if err := checkScope(ctx, ""); err != nil {
		return nil, err
	}
	file, err := root.OpenImmutableRegular(windowsRevisionDatabase)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			err = errors.Join(ErrStoreRecoveryRequired, err)
		}
		return nil, err
	}
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(resultErr, file.Close())
		}
	}()
	proofFile, err := root.OpenImmutableRegular(windowsRevisionProof)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			err = errors.Join(ErrStoreRecoveryRequired, err)
		}
		return nil, err
	}
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(resultErr, proofFile.Close())
		}
	}()
	check := func(ctx context.Context, path string) error {
		if err := errors.Join(ctx.Err(), checkScope(ctx, path), root.Verify()); err != nil {
			return err
		}
		return errors.Join(checkWindowsRevisionFile(file, checkFile, layout.sourceSize),
			checkWindowsRevisionFile(proofFile, checkFile, layout.proofSize))
	}
	if err := check(ctx, ""); err != nil {
		return nil, err
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		sidecar, err := root.OpenRegular(windowsRevisionDatabase + suffix)
		if err == nil {
			return nil, errors.Join(ErrStoreRecoveryRequired, sidecar.Close())
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, errors.Join(ErrStoreRecoveryRequired, err)
		}
	}

	var digest [sha256.Size]byte
	if _, err := hex.Decode(digest[:], []byte(proof.root)); err != nil {
		return nil, ErrProfileInput
	}
	raw := &revisionVerifiedReader{source: file, proof: proofFile, layout: layout, expected: digest}
	var header [100]byte
	if _, err := raw.ReadAt(header[:], 0); err != nil {
		return nil, err
	}
	if string(header[:16]) != "SQLite format 3\x00" || header[18] != 1 || header[19] != 1 {
		return nil, ErrStoreRecoveryRequired
	}
	name, registration, err := vfs.New(windowsRevisionFS{raw: raw, file: file})
	if err != nil {
		return nil, err
	}
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(resultErr, registration.Close())
		}
	}()
	query := url.Values{
		"mode": {"ro"}, "immutable": {"1"}, "vfs": {name},
		// A historical generation shares its verified pager across the
		// lookup batches. Keep the metadata working set resident so an
		// update need not repeatedly read and hash the same 64 KiB blocks.
		"_pragma": {"query_only(1)", "trusted_schema(0)", "temp_store(MEMORY)", "cache_size(-32768)"},
	}
	db, err := sql.Open("sqlite", "file:"+windowsRevisionDatabase+"?"+query.Encode())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	reader, err := index.OpenSealedRevisionStage(ctx, db, proof.binding, check)
	if err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return &windowsSealedRevision{
		RevisionStage: reader,
		disk:          raw,
		close:         func() error { return errors.Join(db.Close(), registration.Close(), proofFile.Close(), file.Close()) },
	}, nil
}

func checkWindowsRevisionFile(f *os.File, check func(*os.File) error, size int64) error {
	if err := errors.Join(paths.VerifyRegularFile(f), check(f)); err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil || info.Size() != size {
		return errors.Join(ErrStoreRecoveryRequired, err)
	}
	return nil
}

type windowsRevisionFS struct {
	raw  *revisionVerifiedReader
	file *os.File
}

func (f windowsRevisionFS) Open(name string) (fs.File, error) {
	if name != windowsRevisionDatabase {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return &windowsRevisionFile{SectionReader: io.NewSectionReader(f.raw, 0, f.raw.layout.sourceSize), file: f.file}, nil
}

type windowsRevisionFile struct {
	*io.SectionReader
	file *os.File
}

func (f *windowsRevisionFile) Close() error               { return nil }
func (f *windowsRevisionFile) Stat() (fs.FileInfo, error) { return f.file.Stat() }

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/paths"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/store/sqlite/index"
	"golang.org/x/sys/windows"
	modsqlite "modernc.org/sqlite"
)

func buildWindowsRevisionDraft(ctx context.Context, data windowsMaintenanceFiles, head windowsRevisionHead, budget int64,
	input WindowsRevisionBuildScope, build func(WindowsRevisionBuildScope) (index.RevisionManifest, error),
) (out windowsRevisionHead, resultErr error) {
	if err := createWindowsRevisionDatabase(ctx, data); err != nil {
		return out, err
	}
	if err := data.checkWindowsRevisionSidecars(); err != nil {
		return out, err
	}
	dir, err := data.control.CanonicalPath()
	if err != nil {
		return out, err
	}
	main, err := data.control.OpenRegular(windowsRevisionDatabase)
	if err != nil {
		return out, err
	}
	defer func() { resultErr = errors.Join(resultErr, main.Close()) }()
	authorize := func(ctx context.Context, path string) error {
		if err := input.Check(ctx, path); err != nil || path != "" {
			return err
		}
		return errors.Join(data.control.Verify(), paths.VerifyRegularFile(main), data.acl.check(main))
	}
	manifest, err := populateWindowsRevision(ctx, filepath.Join(dir, windowsRevisionDatabase), budget, input, authorize, build)
	if err != nil {
		return out, windowsRevisionDiskError(err)
	}
	if err := data.requireAbsent(windowsRevisionDatabase+"-wal", windowsRevisionDatabase+"-shm", windowsRevisionDatabase+"-journal"); err != nil {
		return out, errors.Join(ErrStoreRecoveryRequired, err)
	}
	if err := authorize(ctx, ""); err != nil {
		return out, err
	}
	size, digest, err := data.sealWindowsRevisionData(ctx)
	if err != nil {
		return out, windowsRevisionDiskError(err)
	}
	generation, err := windowsMaintenanceID()
	if err != nil {
		return out, err
	}
	head.ProofRoot, head.DatabaseSize, head.Generation, head.Manifest = digest, size, generation, manifest
	return head, nil
}

func createWindowsRevisionDatabase(ctx context.Context, files windowsMaintenanceFiles) (resultErr error) {
	dir, err := files.directory(ctx)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, dir.Close()) }()
	sd, err := (windowsControlACL{owner: files.acl.owner}).descriptor()
	if err != nil {
		return err
	}
	main, err := openWindowsControlEntry(dir, windowsRevisionDatabase, sd, false, windows.FILE_OPEN_IF)
	if err != nil {
		return windowsRevisionDiskError(err)
	}
	return errors.Join(paths.VerifyRegularFile(main), files.acl.check(main), main.Close())
}

func populateWindowsRevision(ctx context.Context, path string, budget int64, input WindowsRevisionBuildScope,
	authorize func(context.Context, string) error, build func(WindowsRevisionBuildScope) (index.RevisionManifest, error),
) (_ index.RevisionManifest, resultErr error) {
	db, err := sql.Open("sqlite", windowsSQLiteRW(path))
	if err != nil {
		return index.RevisionManifest{}, err
	}
	db.SetMaxOpenConns(1)
	defer func() { resultErr = errors.Join(resultErr, db.Close()) }()
	var pageSize, count, limit int64
	if err := db.QueryRowContext(ctx, "PRAGMA page_size").Scan(&pageSize); err != nil || pageSize < 512 {
		return index.RevisionManifest{}, errors.Join(ErrStoreRecoveryRequired, err)
	}
	if err := db.QueryRowContext(ctx, "PRAGMA page_count").Scan(&count); err != nil {
		return index.RevisionManifest{}, err
	}
	const sqliteMaxPages = 4294967294
	maxPages := min(budget/pageSize, int64(sqliteMaxPages))
	if maxPages < 1 || count > maxPages {
		return index.RevisionManifest{}, ErrStateLimit
	}
	if err := db.QueryRowContext(ctx, fmt.Sprintf("PRAGMA max_page_count=%d", maxPages)).Scan(&limit); err != nil || limit != maxPages {
		return index.RevisionManifest{}, errors.Join(ErrStateLimit, err)
	}
	var journal string
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode=WAL").Scan(&journal); err != nil || journal != "wal" {
		return index.RevisionManifest{}, errors.Join(ErrStoreRecoveryRequired, err)
	}
	stage, err := index.OpenRevisionStage(ctx, db, input.Digest, authorize)
	if err != nil {
		return index.RevisionManifest{}, err
	}
	input.Stage = stage
	stage.SetRevisionOriginReader(input.ResolveOrigin)
	expected, err := build(input)
	if err != nil {
		return index.RevisionManifest{}, err
	}
	manifest, err := stage.Manifest(ctx)
	if err != nil || manifest != expected {
		return index.RevisionManifest{}, errors.Join(index.ErrRevisionStageConflict, err)
	}
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode=DELETE").Scan(&journal); err != nil || journal != "delete" {
		return index.RevisionManifest{}, errors.Join(ErrStoreRecoveryRequired, err)
	}
	return manifest, nil
}

func (j windowsMaintenanceFiles) checkWindowsRevisionSidecars() error {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		file, err := j.control.OpenRegular(windowsRevisionDatabase + suffix)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if err := errors.Join(j.acl.check(file), paths.VerifyRegularFile(file), file.Close()); err != nil {
			return err
		}
	}
	return nil
}

func (j windowsMaintenanceFiles) sealWindowsRevisionData(ctx context.Context) (_ int64, _ string, resultErr error) {
	dir, err := j.directory(ctx)
	if err != nil {
		return 0, "", err
	}
	defer func() { resultErr = errors.Join(resultErr, dir.Close()) }()
	main, err := j.control.OpenImmutableRegular(windowsRevisionDatabase)
	if err != nil {
		return 0, "", err
	}
	defer func() { resultErr = errors.Join(resultErr, main.Close()) }()
	if err := j.acl.check(main); err != nil {
		return 0, "", err
	}
	info, err := main.Stat()
	if err != nil {
		return 0, "", err
	}
	layout, err := newRevisionProofLayout(info.Size())
	if err != nil {
		return 0, "", err
	}
	descriptor, err := (windowsControlACL{owner: j.acl.owner}).descriptor()
	if err != nil {
		return 0, "", err
	}
	proof, err := openWindowsControlEntry(dir, "proof.pending", descriptor, true, windows.FILE_OPEN_IF)
	if err != nil {
		return 0, "", err
	}
	defer func() { resultErr = errors.Join(resultErr, proof.Close()) }()
	if err := errors.Join(j.acl.check(proof), paths.VerifyRegularFile(proof)); err != nil {
		return 0, "", err
	}
	if err := proof.Truncate(0); err != nil {
		return 0, "", err
	}
	digest, err := buildRevisionProof(ctx, main, proof, layout)
	if err != nil {
		return 0, "", err
	}
	if err := errors.Join(proof.Sync(), ctx.Err(), j.control.Verify(), j.acl.check(dir), paths.VerifyRegularFile(main)); err != nil {
		return 0, "", err
	}
	if err := renameWindowsControlEntry(proof, windowsRevisionProof, true); err != nil {
		return 0, "", err
	}
	return info.Size(), fmt.Sprintf("%x", digest), proof.Sync()
}

func windowsRevisionDiskError(err error) error {
	var sqliteErr *modsqlite.Error
	if errors.Is(err, windows.ERROR_DISK_FULL) || errors.Is(err, windows.ERROR_HANDLE_DISK_FULL) ||
		errors.As(err, &sqliteErr) && sqliteErr.Code()&255 == 13 { // SQLITE_FULL, including extended codes.
		return errors.Join(ErrStateLimit, err)
	}
	return err
}

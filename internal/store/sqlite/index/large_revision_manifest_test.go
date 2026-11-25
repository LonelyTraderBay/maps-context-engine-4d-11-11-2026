package index

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestRevisionManifestStreamsCompleteCoverage(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", fixtureSQLiteURI(filepath.Join(t.TempDir(), "stage.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA journal_mode=WAL"); err != nil {
		t.Fatal(err)
	}
	binding := strings.Repeat("c", 64)
	stage, err := OpenRevisionStage(ctx, db, binding, func(ctx context.Context, _ string) error { return ctx.Err() })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stage.Manifest(ctx); !errors.Is(err, ErrRevisionStageConflict) {
		t.Fatalf("manifest returned for incomplete capture: %v", err)
	}
	fileHash := fmt.Sprintf("%x", sha256.Sum256([]byte("test")))
	if err := stage.CommitBatch(ctx, RevisionStageBatch{Number: 1, Complete: true, Parts: []RevisionStagePart{
		{Entry: 1, Path: "ü.dart", FileSize: 4, FileSHA256: fileHash, Data: []byte("test")},
		{Entry: 2, Exclusion: "path_policy"},
	}}); err != nil {
		t.Fatal(err)
	}

	wire := fmt.Sprintf("[1,%q]\n[1,\"ü.dart\",4,%q,\"\"]\n[2,\"\",0,\"\",\"path_policy\"]\n", binding, fileHash)
	want := RevisionManifest{Digest: fmt.Sprintf("%x", sha256.Sum256([]byte(wire))), Entries: 2, SourceFiles: 1, SourceBytes: 4}
	got, err := stage.Manifest(ctx)
	if err != nil || got != want {
		t.Fatalf("manifest: %+v, want %+v, error %v", got, want, err)
	}
	if _, err := db.Exec("UPDATE revision_stage_files SET entry=3 WHERE entry=2"); err != nil {
		t.Fatal(err)
	}
	if out, err := stage.Manifest(ctx); !errors.Is(err, ErrRevisionStageConflict) || out != (RevisionManifest{}) {
		t.Fatalf("missing membership admitted: %+v, %v", out, err)
	}
}

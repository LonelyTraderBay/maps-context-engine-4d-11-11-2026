package index

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/inventory"
)

func TestRevisionOriginReusesVerifiedSourceAndSearch(t *testing.T) {
	ctx := context.Background()
	open := func(name string) (*sql.DB, *RevisionStage) {
		t.Helper()
		db, err := sql.Open("sqlite", fixtureSQLiteURI(filepath.Join(t.TempDir(), "stage.db")))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		db.SetMaxOpenConns(1)
		if _, err := db.Exec("PRAGMA journal_mode=WAL"); err != nil {
			t.Fatal(err)
		}
		stage, err := OpenRevisionStage(ctx, db, strings.Repeat(name, 64), func(context.Context, string) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		return db, stage
	}
	baseDB, base := open("a")
	body := []byte("some incremental marker text\n")
	oid := fmt.Sprintf("%x", sha1.Sum([]byte(fmt.Sprintf("blob %d\x00%s", len(body), body))))
	sha := fmt.Sprintf("%x", sha256.Sum256(body))
	part := RevisionStagePart{Entry: 1, Path: "old.dart", FileSize: int64(len(body)), FileSHA256: sha, Data: body, ObjectID: oid}
	_, legacy := open("c")
	oldPart := part
	oldPart.ObjectID = ""
	if err := legacy.CommitBatch(ctx, RevisionStageBatch{Number: 1, Parts: []RevisionStagePart{oldPart}}); err != nil {
		t.Fatal(err)
	}
	if err := legacy.CommitBatch(ctx, RevisionStageBatch{Number: 1, Parts: []RevisionStagePart{part}}); err != nil {
		t.Fatalf("old draft cannot resume after object metadata support: %v", err)
	}
	if err := legacy.CommitBatch(ctx, RevisionStageBatch{Number: 2, Complete: true}); err != nil {
		t.Fatal(err)
	}
	if err := base.CommitBatch(ctx, RevisionStageBatch{Number: 1, Complete: true, Parts: []RevisionStagePart{part}}); err != nil {
		t.Fatal(err)
	}
	reusable, err := base.ReusableRevisionSources(ctx, []inventory.RevisionTreeEntry{
		{Sequence: 1, Path: part.Path, ObjectID: oid, Size: part.FileSize},
	})
	previous := reusable[1]
	if err != nil || previous.Origin == nil || previous.FileSHA256 != sha {
		t.Fatalf("reuse metadata %+v, %v", previous, err)
	}
	db, next := open("b")
	previous.Entry, previous.Path = 1, "renamed.dart"
	delta := RevisionStageBatch{Number: 1, Complete: true, Parts: []RevisionStagePart{previous}}
	if err := next.CommitBatch(ctx, delta); !errors.Is(err, ErrRevisionStageConflict) {
		t.Fatalf("unverified origin should fail before commit: %v", err)
	}
	resolve := func(ctx context.Context, binding string, use func(*RevisionStage) error) error {
		if binding != strings.Repeat("a", 64) {
			return ErrRevisionStageConflict
		}
		return use(base)
	}
	next.SetRevisionOriginReader(resolve)
	if err := next.CommitBatch(ctx, delta); err != nil {
		t.Fatal(err)
	}
	for _, fixture := range []struct {
		db   *sql.DB
		want int
	}{
		{baseDB, 1}, {db, 0},
	} {
		for _, table := range []string{"revision_stage_chunks", "revision_stage_fts"} {
			var count int
			if err := fixture.db.QueryRow("SELECT count(*) FROM " + table).Scan(&count); err != nil || count != fixture.want {
				t.Fatalf("unexpected physical writes in %s: %d, %v", table, count, err)
			}
		}
	}
	next.SetRevisionOriginReader(nil)
	if _, err := next.ReadSourceRange(ctx, RevisionSourceRangeRequest{Path: previous.Path, FileSHA256: sha, End: int64(len(body))}); !errors.Is(err, ErrRevisionStageConflict) {
		t.Fatalf("shared data had no verified origin: %v", err)
	}
	next.SetRevisionOriginReader(resolve)
	found, err := next.SearchRevisionText(ctx, RevisionTextRequest{Query: "marker", Limit: 5, MaxChunks: 8})
	if err != nil || len(found.Hits) != 1 || found.Hits[0].Path != "renamed.dart" || found.Hits[0].Start != 17 {
		t.Fatalf("search did not resolve reused source: %+v, %v", found, err)
	}
	rangeBytes, err := next.ReadSourceRange(ctx, RevisionSourceRangeRequest{Path: previous.Path, FileSHA256: sha, End: int64(len(body))})
	if err != nil || string(rangeBytes.Data) != string(body) {
		t.Fatalf("reused source did not match rebuilt bytes: %q, %v", rangeBytes.Data, err)
	}

	_, mixed := open("d")
	verifiedGroups := 0
	mixed.SetRevisionOriginReader(func(ctx context.Context, binding string, use func(*RevisionStage) error) error {
		verifiedGroups++
		return resolve(ctx, binding, use)
	})
	filler := []byte("unrelated source")
	fillerHash := fmt.Sprintf("%x", sha256.Sum256(filler))
	for batch := int64(1); batch <= 3; batch++ {
		work := RevisionStageBatch{Number: batch}
		for row := int64(1); row <= 90; row++ {
			entry := (batch-1)*90 + row
			work.Parts = append(work.Parts, RevisionStagePart{Entry: entry, Path: fmt.Sprintf("a%03d.dart", entry),
				FileSize: int64(len(filler)), FileSHA256: fillerHash, Data: filler})
		}
		if err := mixed.CommitBatch(ctx, work); err != nil {
			t.Fatal(err)
		}
	}
	previous.Entry, previous.Path = 271, "z-renamed.dart"
	alias := previous
	alias.Entry, alias.Path = 272, "zz-copied.dart"
	if err := mixed.CommitBatch(ctx, RevisionStageBatch{Number: 4, Complete: true, Parts: []RevisionStagePart{previous, alias}}); err != nil {
		t.Fatal(err)
	}
	if verifiedGroups != 1 {
		t.Fatalf("the origin should be opened once per durable batch, got %d", verifiedGroups)
	}
	anchored, err := mixed.SearchRevisionText(ctx, RevisionTextRequest{Query: "incremental marker", Limit: 5, MaxChunks: 8})
	if err != nil || len(anchored.Hits) != 2 || anchored.Hits[0].Path != previous.Path || anchored.Hits[0].Start != 5 || anchored.Hits[1].Path != alias.Path {
		t.Fatalf("FTS lookup did not map verified historical candidates onto the current path: %+v, %v", anchored, err)
	}
}

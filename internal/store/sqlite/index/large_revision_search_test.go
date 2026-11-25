package index

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestRevisionTextCursorPreservesBoundaryAndOrder(t *testing.T) {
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
	stage, err := OpenRevisionStage(ctx, db, strings.Repeat("c", 64), func(context.Context, string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	var parts []RevisionStagePart
	rows := []struct {
		path, body string
		split      int
	}{
		{"z.dart", "x-marker-x", 5},
		{"a.dart", "marker-marker", 8},
		{"dư/中.dart", "xmarker", 2},
	}
	for i, row := range rows {
		hash := fmt.Sprintf("%x", sha256.Sum256([]byte(row.body)))
		for begin, end := 0, row.split; begin < len(row.body); end = len(row.body) {
			parts = append(parts, RevisionStagePart{Entry: int64(i + 1), Path: row.path, FileSize: int64(len(row.body)),
				FileSHA256: hash, Offset: int64(begin), Data: []byte(row.body[begin:end])})
			begin = end
		}
	}
	if err := stage.CommitBatch(ctx, RevisionStageBatch{Number: 1, Parts: parts, Complete: true}); err != nil {
		t.Fatal(err)
	}
	var got []string
	request := RevisionTextRequest{Query: "marker", Limit: 1, MaxChunks: 2}
	for i := 0; i < 20; i++ {
		page, err := stage.SearchRevisionText(ctx, request)
		if err != nil {
			t.Fatal(err)
		}
		for _, hit := range page.Hits {
			got = append(got, fmt.Sprintf("%s:%d", hit.Path, hit.Start))
		}
		if page.Next == nil {
			break
		}
		request.After = page.Next
	}
	want := []string{"a.dart:0", "a.dart:7", "dư/中.dart:1", "z.dart:2"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected cursor stream: %q", got)
	}
}

func TestRevisionTextUsesFTSCandidatesWithoutChangingExactMatches(t *testing.T) {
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
	stage, err := OpenRevisionStage(ctx, db, strings.Repeat("e", 64), func(context.Context, string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	part := func(entry int64, path, body string, begin, end int) RevisionStagePart {
		return RevisionStagePart{Entry: entry, Path: path, FileSize: int64(len(body)), Offset: int64(begin),
			FileSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(body))), Data: []byte(body[begin:end])}
	}
	var numbered int64
	for batch := int64(1); batch <= 3; batch++ {
		var filler []RevisionStagePart
		for i := 0; i < 90; i++ {
			numbered++
			filler = append(filler, part(numbered, fmt.Sprintf("a%03d.dart", numbered), "filler", 0, 6))
		}
		if err := stage.CommitBatch(ctx, RevisionStageBatch{Number: batch, Parts: filler}); err != nil {
			t.Fatal(err)
		}
	}
	const split = "甲_maps_Stem901tail"
	tail := []RevisionStagePart{
		part(271, "embedded.dart", "brandStem901tail", 0, len("brandStem901tail")),
		part(272, "normalized.dart", "maps_STEM901tail", 0, len("maps_STEM901tail")),
		part(273, "source.dart", split, 0, 11),
		part(273, "source.dart", split, 11, len(split)),
		part(274, "z-end.dart", "maps_Stem901", 0, len("maps_Stem901")),
	}
	if err := stage.CommitBatch(ctx, RevisionStageBatch{Number: 4, Parts: tail, Complete: true}); err != nil {
		t.Fatal(err)
	}
	request := RevisionTextRequest{Query: "maps_Stem901", Limit: 1, MaxChunks: 8}
	first, err := stage.SearchRevisionText(ctx, request)
	if err != nil || len(first.Hits) != 1 || first.Hits[0].Path != "source.dart" || first.Hits[0].Start != 4 || first.Next == nil {
		t.Fatalf("target should be reachable past more than one metadata page: %+v, %v", first, err)
	}
	request.After = first.Next
	second, err := stage.SearchRevisionText(ctx, request)
	if err != nil || len(second.Hits) != 1 || second.Hits[0].Path != "z-end.dart" {
		t.Fatalf("filtered cursor lost a verified hit: %+v, %v", second, err)
	}
	fallback, err := stage.SearchRevisionText(ctx, RevisionTextRequest{Query: "Stem901", Limit: 5, MaxChunks: 10,
		After: &RevisionTextPosition{Path: "embedded.dart", Entry: 271}})
	if err != nil || len(fallback.Hits) != 3 || fallback.Hits[0].Path != "embedded.dart" || fallback.Hits[0].Start != 5 {
		t.Fatalf("substring embedded in a token was lost: %+v, %v", fallback, err)
	}
	// Simulate a checkpoint written by the earlier stage format. It must
	// keep the original FTS projection and still support read and resume.
	if stage.captureBatchParts != maxRevisionBatchParts {
		t.Fatal("new captures did not adopt the bounded metadata batch")
	}
	if _, err := db.Exec("DROP TABLE revision_stage_fts_docs; DROP TABLE revision_stage_batch_options"); err != nil {
		t.Fatal(err)
	}
	legacy, err := OpenRevisionStage(ctx, db, strings.Repeat("e", 64), func(context.Context, string) error { return nil })
	if err != nil || legacy.hasFTSDocs || legacy.captureBatchParts != 96 {
		t.Fatalf("legacy stage could not reopen with its original format: %v", err)
	}
	request.After = nil
	reopened, err := legacy.SearchRevisionText(ctx, request)
	if err != nil || !reflect.DeepEqual(first, reopened) {
		t.Fatalf("checkpoint compatibility changed FTS results: %+v, %v", reopened, err)
	}
}

func TestRevisionTextCursorSkipsDenseCandidateDocuments(t *testing.T) {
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
	stage, err := OpenRevisionStage(ctx, db, strings.Repeat("f", 64), func(context.Context, string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	const upper = "maps_STEM901\n"
	const lower = "maps_Stem901"
	const number = 258
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Repeat(upper, number))))
	for i := 0; i < number; {
		batch := RevisionStageBatch{Number: int64(i/86 + 1)}
		for j := 0; j < 86; j++ {
			batch.Parts = append(batch.Parts, RevisionStagePart{Entry: 1, Path: "a-dense.dart", FileSize: number * int64(len(upper)), FileSHA256: hash,
				Offset: int64(i * len(upper)), Data: []byte(upper)})
			i++
		}
		if err := stage.CommitBatch(ctx, batch); err != nil {
			t.Fatal(err)
		}
	}
	if err := stage.CommitBatch(ctx, RevisionStageBatch{Number: 4, Complete: true, Parts: []RevisionStagePart{
		{Entry: 2, Path: "b-exact.dart", FileSize: int64(len(lower)), FileSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(lower))), Data: []byte(lower)},
	}}); err != nil {
		t.Fatal(err)
	}
	input := RevisionTextRequest{Query: lower, Limit: 3, MaxChunks: 512}
	first, err := stage.SearchRevisionText(ctx, input)
	if err != nil || len(first.Hits) != 0 || first.Next == nil || first.Next.End != number*int64(len(upper)) {
		t.Fatalf("dense false candidates did not advance the cursor: %+v, %v", first, err)
	}
	input.After = first.Next
	next, err := stage.SearchRevisionText(ctx, input)
	if err != nil || len(next.Hits) != 1 || next.Hits[0].Path != "b-exact.dart" || next.Next != nil {
		t.Fatalf("filtered restart did not reach next file: %+v, %v", next, err)
	}
}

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
	"time"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/policy"
)

func TestLargeBatchResumesWithoutDuplicateRows(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "revision.db")
	job := strings.Repeat("a", 64)
	allowed := func(context.Context, string) error { return nil }
	reopen := func(authorize func(context.Context, string) error) (*sql.DB, *RevisionStage) {
		t.Helper()
		db, err := sql.Open("sqlite", fixtureSQLiteURI(path))
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(1)
		t.Cleanup(func() { _ = db.Close() })
		if _, err := db.ExecContext(ctx, "PRAGMA journal_mode=WAL"); err != nil {
			t.Fatal(err)
		}
		stage, err := OpenRevisionStage(ctx, db, job, authorize)
		if err != nil {
			t.Fatal(err)
		}
		return db, stage
	}
	part := func(entry int64, name, body string) RevisionStagePart {
		return RevisionStagePart{Entry: entry, Path: name, FileSize: int64(len(body)),
			FileSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(body))), Data: []byte(body)}
	}
	first := part(1, "lib/one.dart", "first\r\nfile")
	second := part(2, "lib/two.dart", "second file")
	third := part(3, "lib/three.dart", "third file")
	finalFile := part(4, "lib/four.dart", "")
	firstHash := first.FileSHA256
	first.Data = first.Data[:5]
	firstTail := part(1, first.Path, "first\r\nfile")
	firstTail.Offset = int64(len(first.Data))
	firstTail.Data = firstTail.Data[firstTail.Offset:]
	firstTail.FileSHA256 = firstHash

	db, initial := reopen(allowed)
	one := RevisionStageBatch{Number: 1, Parts: []RevisionStagePart{first}}
	if err := initial.CommitBatch(ctx, one); err != nil {
		t.Fatal(err)
	}
	cp, err := initial.Checkpoint(ctx)
	if err != nil || cp.Batches != 1 || cp.CompletedFiles != 0 || cp.NextOffset != 5 {
		t.Fatalf("initial checkpoint: %#v, %v", cp, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db, revoked := reopen(func(_ context.Context, name string) error {
		if name == second.Path {
			return policy.ErrDeniedPath
		}
		return nil
	})
	two := RevisionStageBatch{Number: 2, Parts: []RevisionStagePart{firstTail, second}}
	if err := revoked.CommitBatch(ctx, two); !errors.Is(err, policy.ErrDeniedPath) {
		t.Fatalf("mid-batch failure: %v", err)
	}
	afterFailure, err := revoked.Checkpoint(ctx)
	if err != nil || afterFailure != cp {
		t.Fatalf("failed batch moved checkpoint: %#v, %v", afterFailure, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db, resumed := reopen(allowed)
	three := RevisionStageBatch{Number: 3, Parts: []RevisionStagePart{third, finalFile}, Complete: true}
	for _, batch := range []RevisionStageBatch{one, two, two, three, three} {
		if err := resumed.CommitBatch(ctx, batch); err != nil {
			t.Fatalf("batch %d: %v", batch.Number, err)
		}
	}
	corrupt := one
	corrupt.Parts = append([]RevisionStagePart{}, one.Parts...)
	corrupt.Parts[0].Data = []byte("wrong")
	if err := resumed.CommitBatch(ctx, corrupt); !errors.Is(err, ErrRevisionStageConflict) {
		t.Fatalf("changed retry: %v", err)
	}
	cp, err = resumed.Checkpoint(ctx)
	if err != nil || cp.Batches != 3 || cp.CompletedFiles != 4 || cp.NextOffset != 0 || !cp.Complete {
		t.Fatalf("completed checkpoint: %#v, %v", cp, err)
	}
	var files, chunks int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM revision_stage_files").Scan(&files); err != nil || files != 4 {
		t.Fatalf("file count %d, %v", files, err)
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM revision_stage_chunks").Scan(&chunks); err != nil || chunks != 4 {
		t.Fatalf("chunk count %d, %v", chunks, err)
	}
	if _, err := OpenRevisionStage(ctx, db, strings.Repeat("b", 64), allowed); !errors.Is(err, ErrRevisionStageConflict) {
		t.Fatalf("different job was admitted: %v", err)
	}
}

func TestLargeSearchCrossesChunkBoundary(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	db, err := sql.Open("sqlite", fixtureSQLiteURI(filepath.Join(t.TempDir(), "revision.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, "PRAGMA journal_mode=WAL"); err != nil {
		t.Fatal(err)
	}
	stage, err := OpenRevisionStage(ctx, db, strings.Repeat("a", 64), func(context.Context, string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	const chunkBytes = 1 << 20
	body := strings.Repeat("a ", chunkBytes/2-2) + "héllo world\r\n" + strings.Repeat("a ", 4<<20) + "last line"
	const phrase = "héllo world"
	file := RevisionStagePart{
		Entry: 1, Path: "lib/large.dart", FileSize: int64(len(body)),
		FileSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(body))),
	}
	var batch int64
	for offset := 0; offset < len(body); offset += chunkBytes {
		end := min(offset+chunkBytes, len(body))
		part := file
		part.Offset = int64(offset)
		part.Data = []byte(body[offset:end])
		batch++
		if err := stage.CommitBatch(ctx, RevisionStageBatch{Number: batch, Parts: []RevisionStagePart{part}, Complete: end == len(body)}); err != nil {
			t.Fatalf("batch %d: %v", batch, err)
		}
	}
	var hits int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM revision_stage_fts WHERE revision_stage_fts MATCH ?", "\"héllo world\"").Scan(&hits); err != nil || hits == 0 {
		t.Fatalf("FTS missed terms crossing source chunks: hits %d, err %v", hits, err)
	}
	for _, query := range []string{phrase, "world\r\na ", "last line"} {
		offset, err := stage.FindTextInFile(ctx, file.Path, query)
		if err != nil || offset != int64(strings.Index(body, query)) {
			t.Fatalf("locate %q: offset %d, expected %d, %v", query, offset, strings.Index(body, query), err)
		}
	}
}

func TestLargeStageKeepsExcludedInventoryWithoutSource(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	db, err := sql.Open("sqlite", fixtureSQLiteURI(filepath.Join(t.TempDir(), "revision.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, "PRAGMA journal_mode=WAL"); err != nil {
		t.Fatal(err)
	}
	stage, err := OpenRevisionStage(ctx, db, strings.Repeat("a", 64), func(context.Context, string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	exposed := RevisionStageBatch{Number: 1, Parts: []RevisionStagePart{{Entry: 1, Path: ".env", Exclusion: "path_policy"}}}
	if err := stage.CommitBatch(ctx, exposed); err == nil {
		t.Fatal("private path should not be retained")
	}
	withBody := RevisionStageBatch{Number: 1, Parts: []RevisionStagePart{{Entry: 1, Path: "lib/a.dart", Exclusion: "content_policy", Data: []byte("test marker")}}}
	if err := stage.CommitBatch(ctx, withBody); err == nil {
		t.Fatal("excluded row should not retain source")
	}
	batch := RevisionStageBatch{Number: 1, Complete: true, Parts: []RevisionStagePart{
		{Entry: 1, Exclusion: "path_policy"},
		{Entry: 2, Path: "lib/a.dart", Exclusion: "content_policy", FileSize: 61},
	}}
	if err := stage.CommitBatch(ctx, batch); err != nil {
		t.Fatal(err)
	}
	var excluded, privateNames, chunks int
	err = db.QueryRowContext(ctx, "SELECT count(*),sum(CASE WHEN exclusion='path_policy' AND path IS NOT NULL THEN 1 ELSE 0 END) FROM revision_stage_files").Scan(&excluded, &privateNames)
	if err != nil || excluded != 2 || privateNames != 0 {
		t.Fatalf("excluded=%d private=%d error=%v", excluded, privateNames, err)
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM revision_stage_chunks").Scan(&chunks); err != nil || chunks != 0 {
		t.Fatalf("excluded bodies %d, %v", chunks, err)
	}
}

func TestRevisionStageReadsOnlyMatchingRanges(t *testing.T) {
	for _, chunks := range []int{2, 7} {
		t.Run(fmt.Sprint(chunks), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			db, err := sql.Open("sqlite", fixtureSQLiteURI(filepath.Join(t.TempDir(), "revision.db")))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			db.SetMaxOpenConns(1)
			if _, err := db.ExecContext(ctx, "PRAGMA journal_mode=WAL"); err != nil {
				t.Fatal(err)
			}
			stage, err := OpenRevisionStage(ctx, db, strings.Repeat("a", 64), func(context.Context, string) error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			const chunkSize = 64 << 10
			partData := strings.Repeat("ab ", chunkSize/3) + strings.Repeat("x", chunkSize%3)
			whole := strings.Repeat(partData, chunks)
			hash := fmt.Sprintf("%x", sha256.Sum256([]byte(whole)))
			for i := 0; i < chunks; i++ {
				part := RevisionStagePart{Entry: 1, Path: "lib/a.dart", FileSize: int64(len(whole)), FileSHA256: hash,
					Offset: int64(i * chunkSize), Data: []byte(partData)}
				batch := RevisionStageBatch{Number: int64(i + 1), Parts: []RevisionStagePart{part}, Complete: i == chunks-1}
				if err := stage.CommitBatch(ctx, batch); err != nil {
					t.Fatal(err)
				}
			}
			req := RevisionSourceRangeRequest{Path: "lib/a.dart", FileSHA256: hash, Start: 32, End: 38}
			result, err := stage.ReadSourceRange(ctx, req)
			if err != nil || string(result.Data) != whole[req.Start:req.End] || result.ChunksRead != 1 || result.BytesRead != chunkSize {
				t.Fatalf("range: %#v, error %v", result, err)
			}
			req.Start, req.End = chunkSize-2, chunkSize+2
			result, err = stage.ReadSourceRange(ctx, req)
			if err != nil || string(result.Data) != whole[req.Start:req.End] || result.ChunksRead != 2 {
				t.Fatalf("cross-chunk range: %#v, error %v", result, err)
			}
			req.FileSHA256 = strings.Repeat("b", 64)
			if result, err := stage.ReadSourceRange(ctx, req); !errors.Is(err, ErrRevisionStageConflict) || result.Data != nil {
				t.Fatalf("changed file identity: %#v, error %v", result, err)
			}
			req.FileSHA256 = hash
			if _, err := db.ExecContext(ctx, "UPDATE revision_stage_chunks SET body=? WHERE entry=1 AND offset=0", []byte(strings.Repeat("z", chunkSize))); err != nil {
				t.Fatal(err)
			}
			if result, err := stage.ReadSourceRange(ctx, req); !errors.Is(err, ErrRevisionStageConflict) || result.Data != nil {
				t.Fatalf("tampered source range: %#v, error %v", result, err)
			}
		})
	}
}

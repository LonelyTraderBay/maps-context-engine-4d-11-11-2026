package index

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/inventory"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/paths"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/policy"
)

func TestLargeStageMatchesVittradeCopy(t *testing.T) {
	repo, oracleFile := os.Getenv("MCE4D_XL01_COPY"), os.Getenv("MCE4D_XL01_ORACLE")
	if repo == "" || oracleFile == "" {
		t.Skip("requires the isolated Vittrade copy and independent oracle")
	}
	if !filepath.IsAbs(repo) || !filepath.IsAbs(oracleFile) {
		t.Fatal("fixture paths must be absolute")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	source, err := paths.OpenRoot(repo)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	authorize := func(ctx context.Context, _ string) error { return errors.Join(ctx.Err(), source.Verify()) }

	const maxFile = 16 << 20
	scanner, err := policy.NewScanner(maxFile)
	if err != nil {
		t.Fatal(err)
	}
	oracle, err := os.Open(oracleFile)
	if err != nil {
		t.Fatal(err)
	}
	defer oracle.Close()

	dbPath := filepath.Join(t.TempDir(), "revision.db")
	scope := strings.Repeat("a", 64)
	open := func() (*sql.DB, *RevisionStage) {
		t.Helper()
		db, err := sql.Open("sqlite", fixtureSQLiteURI(dbPath))
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(1)
		t.Cleanup(func() { _ = db.Close() })
		if _, err := db.ExecContext(ctx, "PRAGMA journal_mode=WAL"); err != nil {
			t.Fatal(err)
		}
		stage, err := OpenRevisionStage(ctx, db, scope, authorize)
		if err != nil {
			t.Fatal(err)
		}
		return db, stage
	}

	db, stage := open()
	scan := bufio.NewScanner(oracle)
	batch := RevisionStageBatch{Number: 1}
	payload := 0
	flush := func(complete bool) {
		t.Helper()
		batch.Complete = complete
		if err := stage.CommitBatch(ctx, batch); err != nil {
			t.Fatalf("staging batch %d: %v", batch.Number, err)
		}
		if batch.Number == 12 {
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			db, stage = open()
			if err := stage.CommitBatch(ctx, batch); err != nil {
				t.Fatalf("retry after reopening: %v", err)
			}
		}
		batch = RevisionStageBatch{Number: batch.Number + 1}
		payload = 0
	}
	add := func(part RevisionStagePart) {
		if len(batch.Parts) == 96 || payload+len(part.Data) > 4<<20 {
			flush(false)
		}
		batch.Parts = append(batch.Parts, part)
		payload += len(part.Data)
	}

	manifestOracle := sha256.New()
	encode := json.NewEncoder(manifestOracle)
	if err := encode.Encode([]any{1, scope}); err != nil {
		t.Fatal(err)
	}
	var entryID, admitted, dartAdmitted, dartBlocked, admittedBytes int64
	var counts = map[string]int64{}
	for scan.Scan() {
		var record struct {
			Path   string `json:"path"`
			Mode   string `json:"mode"`
			OID    string `json:"oid"`
			Size   int64  `json:"bytes"`
			SHA256 string `json:"sha256"`
		}
		if err := json.Unmarshal(scan.Bytes(), &record); err != nil {
			t.Fatal(err)
		}
		entryID++
		entry := inventory.RevisionTreeEntry{
			Sequence: entryID, Path: record.Path, Mode: record.Mode, ObjectID: record.OID, Size: record.Size,
		}
		item := RevisionStagePart{Entry: entryID, Path: record.Path, FileSize: record.Size}
		blob, err := inventory.ReadRevisionBlob(ctx, entry, maxFile, scanner, authorize,
			func(_ context.Context, oid string) (io.ReadCloser, error) {
				if oid != record.OID {
					return nil, ErrRevisionStageConflict
				}
				return source.OpenRegular(record.Path)
			})
		switch {
		case errors.Is(err, policy.ErrDeniedPath):
			item.Path, item.FileSize, item.Exclusion = "", 0, "path_policy"
		case errors.Is(err, policy.ErrSecretBlocked):
			item.Exclusion = "content_policy"
		case errors.Is(err, policy.ErrInvalidText):
			item.Exclusion = "binary"
		case err != nil:
			t.Fatalf("capturing entry %d: %v", entryID, err)
		}
		dart := strings.HasSuffix(record.Path, ".dart")
		if item.Exclusion != "" {
			if blob.Bytes != nil || blob.SHA256 != "" {
				t.Fatalf("rejected entry %d retained source", entryID)
			}
			if err := encode.Encode([]any{entryID, item.Path, item.FileSize, "", item.Exclusion}); err != nil {
				t.Fatal(err)
			}
			counts[item.Exclusion]++
			if dart {
				dartBlocked++
			}
			add(item)
			continue
		}

		if blob.SHA256 != record.SHA256 || int64(len(blob.Bytes)) != record.Size {
			t.Fatalf("source identity differs for entry %d", entryID)
		}
		if err := encode.Encode([]any{entryID, record.Path, record.Size, record.SHA256, ""}); err != nil {
			t.Fatal(err)
		}
		admittedBytes += record.Size
		admitted++
		if dart {
			dartAdmitted++
		}
		item.FileSHA256 = blob.SHA256
		if len(blob.Bytes) == 0 {
			add(item)
		}
		for start := 0; start < len(blob.Bytes); start += maxRevisionChunkBytes {
			part := item
			part.Offset = int64(start)
			part.Data = blob.Bytes[start:min(start+maxRevisionChunkBytes, len(blob.Bytes))]
			add(part)
		}
	}
	if err := scan.Err(); err != nil {
		t.Fatal(err)
	}
	flush(true)
	result, err := stage.Checkpoint(ctx)
	if err != nil || !result.Complete || result.CompletedFiles != 4182 || entryID != 4182 || dartAdmitted != 3618 || dartBlocked != 6 {
		t.Fatalf("unexpected checkpoint %+v, Dart admitted %d, Dart excluded %d, error %v", result, dartAdmitted, dartBlocked, err)
	}

	manifest, err := stage.Manifest(ctx)
	expected := RevisionManifest{Digest: fmt.Sprintf("%x", manifestOracle.Sum(nil)), Entries: entryID,
		SourceFiles: admitted, SourceBytes: admittedBytes}
	if err != nil || manifest != expected {
		t.Fatalf("manifest differs from the source oracle: got %+v, want %+v, error %v", manifest, expected, err)
	}
	t.Logf("manifest: entries=%d source-files=%d source-bytes=%d digest=%s",
		manifest.Entries, manifest.SourceFiles, manifest.SourceBytes, manifest.Digest)

	var fileCount, storedSources, excludedBytesReturned int64
	err = db.QueryRowContext(ctx, `
SELECT count(*), sum(CASE WHEN exclusion IS NULL THEN 1 ELSE 0 END),
sum(CASE WHEN exclusion IS NOT NULL AND hash IS NOT NULL THEN 1 ELSE 0 END)
FROM revision_stage_files`).Scan(&fileCount, &storedSources, &excludedBytesReturned)
	if err != nil || fileCount != entryID || storedSources != admitted || excludedBytesReturned != 0 {
		t.Fatalf("staged inventory: %d files, %d source, %d unsafe, error %v", fileCount, storedSources, excludedBytesReturned, err)
	}
	offset, err := stage.FindTextInFile(ctx, "flutter_app/lib/main.dart", "void main() {")
	if err != nil || offset != 607 {
		t.Fatalf("Vittrade source oracle: offset %d, %v", offset, err)
	}
	t.Logf("reopened at batch 12, final: %d files, %d accepted source files, exclusions %v; Dart %d/%d; exact offset %d",
		fileCount, storedSources, counts, dartAdmitted, dartAdmitted+dartBlocked, offset)
}

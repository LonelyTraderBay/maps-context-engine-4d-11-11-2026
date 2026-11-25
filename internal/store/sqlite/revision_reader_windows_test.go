//go:build windows

package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/paths"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/store/sqlite/index"
)

func TestWindowsSealedRevisionReaderDoesNotCopyDatabase(t *testing.T) {
	for _, chunks := range []int{2, 96} {
		t.Run(fmt.Sprint(chunks), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			dir := t.TempDir()
			root, err := paths.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			name := filepath.Join(dir, windowsRevisionDatabase)
			uri := (&url.URL{Scheme: "file", Path: "/" + filepath.ToSlash(name)}).String()
			db, err := sql.Open("sqlite", uri)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			db.SetMaxOpenConns(1)
			if _, err := db.ExecContext(ctx, "PRAGMA journal_mode=WAL"); err != nil {
				t.Fatal(err)
			}
			binding := strings.Repeat("a", 64)
			allowed := true
			authorize := func(ctx context.Context, _ string) error {
				if !allowed {
					return ErrProfileDenied
				}
				return ctx.Err()
			}
			stage, err := index.OpenRevisionStage(ctx, db, binding, authorize)
			if err != nil {
				t.Fatal(err)
			}
			body := strings.Repeat("ab", 32<<10)
			size := int64(len(body) * chunks)
			hash := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Repeat(body, chunks))))
			for i := 0; i < chunks; i++ {
				part := index.RevisionStagePart{Entry: 1, Path: "lib/app.dart", FileSize: size, FileSHA256: hash,
					Offset: int64(i * len(body)), Data: []byte(body)}
				batch := index.RevisionStageBatch{Number: int64(i + 1), Parts: []index.RevisionStagePart{part}, Complete: i == chunks-1}
				if err := stage.CommitBatch(ctx, batch); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := db.ExecContext(ctx, "PRAGMA journal_mode=DELETE"); err != nil {
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			f, err := os.Open(name)
			if err != nil {
				t.Fatal(err)
			}
			info, err := f.Stat()
			if err != nil {
				t.Fatal(err)
			}
			layout, err := newRevisionProofLayout(info.Size())
			if err != nil {
				t.Fatal(err)
			}
			sidecar, err := os.Create(filepath.Join(dir, windowsRevisionProof))
			if err != nil {
				t.Fatal(err)
			}
			digest, err := buildRevisionProof(ctx, f, sidecar, layout)
			if err := errors.Join(err, sidecar.Sync(), sidecar.Close(), f.Close()); err != nil {
				t.Fatal(err)
			}

			expect := windowsRevisionDatabaseProof{binding: binding, size: info.Size(), root: fmt.Sprintf("%x", digest)}
			reader, err := openWindowsSealedRevisionDatabase(ctx, root, expect, paths.VerifyRegularFile, authorize)
			if err != nil {
				t.Fatal(err)
			}
			defer reader.close()
			request := index.RevisionSourceRangeRequest{Path: "lib/app.dart", FileSHA256: hash, Start: 30, End: 34}
			result, err := reader.ReadSourceRange(ctx, request)
			if err != nil || string(result.Data) != "abab" || result.ChunksRead != 1 || result.BytesRead != int64(len(body)) {
				t.Fatalf("range: %#v, %v", result, err)
			}
			t.Logf("db=%d bytes, open+query disk blocks=%d bytes, proof=%d bytes, source chunks=%d",
				info.Size(), reader.disk.dataBytes, reader.disk.proofBytes, result.ChunksRead)
			if reader.disk.dataBytes > 12*revisionDataBlock || chunks > 2 && reader.disk.dataBytes > info.Size()/4 {
				t.Fatalf("query read %d of %d database bytes above its budget", reader.disk.dataBytes, info.Size())
			}
			if writer, err := os.OpenFile(name, os.O_WRONLY, 0); err == nil {
				_ = writer.Close()
				t.Fatal("a writer was admitted while the reader was holding its sealed file")
			}
			allowed = false
			if out, err := reader.ReadSourceRange(ctx, request); !errors.Is(err, ErrProfileDenied) || len(out.Data) != 0 {
				t.Fatalf("revoked reader: %#v, %v", out, err)
			}
			allowed = true
			expect.root = strings.Repeat("b", 64)
			if _, err := openWindowsSealedRevisionDatabase(ctx, root, expect, paths.VerifyRegularFile, authorize); !errors.Is(err, ErrStoreRecoveryRequired) {
				t.Fatalf("changed proof was admitted: %v", err)
			}
		})
	}
}

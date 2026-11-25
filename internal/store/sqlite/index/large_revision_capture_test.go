package index

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/inventory"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/policy"
)

func TestCaptureRevisionFromPinnedObjects(t *testing.T) {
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
	authorize := func(_ context.Context, path string) error {
		if path == "" {
			return nil
		}
		return policy.CheckConfiguredPath(path, []string{"private.dart"})
	}
	binding := strings.Repeat("a", 64)
	stage, err := OpenRevisionStage(ctx, db, binding, authorize)
	if err != nil {
		t.Fatal(err)
	}
	proof, err := os.OpenFile(filepath.Join(t.TempDir(), "proof"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer proof.Close()
	var tree strings.Builder
	bodies := make(map[string]string)
	const sources = 271
	for i := 0; i < sources; i++ {
		name := fmt.Sprintf("lib/%03d.dart", i)
		body := fmt.Sprintf("package test\nmarker_%d\n", i)
		if i == 0 {
			name = "private.dart"
		}
		if i == 1 {
			body = "\x00binary"
		}
		if i == 2 {
			body = "version https://git-lfs.github.com/spec/v1\noid sha256:" + strings.Repeat("a", 64) + "\nsize 1000\n"
		}
		obj := fmt.Sprintf("%x", sha1.Sum([]byte(fmt.Sprintf("blob %d\x00%s", len(body), body))))
		fmt.Fprintf(&tree, "100644 blob %s %d\t%s\x00", obj, len(body), name)
		bodies[obj] = body
	}
	fmt.Fprintf(&tree, "160000 commit %s -\tdep\x00", strings.Repeat("b", 40))
	opens := func(_ context.Context, oid string) (io.ReadCloser, error) {
		body, ok := bodies[oid]
		if !ok {
			return nil, inventory.ErrRevisionObjectMissing
		}
		if body == "package test\nmarker_0\n" {
			t.Fatal("path denial happened after source read")
		}
		return io.NopCloser(strings.NewReader(body)), nil
	}
	paused := errors.New("stopped after durable progress")
	input := RevisionCaptureInput{Tree: strings.NewReader(tree.String()), Open: opens, Proof: proof, MaxFileBytes: 1 << 20, Authorize: authorize,
		FinishTree: func() error { return nil }, Progress: func(p RevisionCaptureProgress) error {
			if p.InventoryComplete {
				t.Fatal("reported inventory complete before end")
			}
			return paused
		}}
	if _, err := stage.CaptureRevision(ctx, input); !errors.Is(err, paused) {
		t.Fatalf("failed pause: %v", err)
	}
	state, err := stage.Checkpoint(ctx)
	if err != nil || state.Batches != 1 || state.Complete {
		t.Fatalf("lost first batch: %+v, %v", state, err)
	}
	input.Tree = strings.NewReader(tree.String())
	input.Progress = nil
	manifest, err := stage.CaptureRevision(ctx, input)
	if err != nil || manifest.Entries != sources+1 || manifest.SourceFiles != sources-3 {
		t.Fatalf("manifest result %+v, %v", manifest, err)
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM revision_stage_files WHERE exclusion IS NOT NULL").Scan(&count); err != nil || count != 4 {
		t.Fatalf("unexpected excluded count: %d, %v", count, err)
	}
	body := "package test\nmarker_100\n"
	verified, err := stage.ReadSourceRange(ctx, RevisionSourceRangeRequest{Path: "lib/100.dart",
		FileSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(body))), End: int64(len(body))})
	if err != nil || string(verified.Data) != body {
		t.Fatalf("published bytes: %q, %v", verified.Data, err)
	}
}

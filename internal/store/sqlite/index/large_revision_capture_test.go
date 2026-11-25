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
		obj := fmt.Sprintf("%x", sha1.Sum([]byte(fmt.Sprintf("blob %d\x00%s", len(body), body))))
		fmt.Fprintf(&tree, "100644 blob %s %d\t%s\x00", obj, len(body), name)
		bodies[obj] = body
	}
	fmt.Fprintf(&tree, "160000 commit %s -\tdep\x00", strings.Repeat("b", 40))
	opensBeforeResume := map[string]int{}
	replaying := false
	opens := func(_ context.Context, oid string) (io.ReadCloser, error) {
		body, ok := bodies[oid]
		if !ok {
			return nil, inventory.ErrRevisionObjectMissing
		}
		if body == "package test\nmarker_0\n" {
			t.Fatal("path denial happened after source read")
		}
		if replaying && body == "package test\nmarker_100\n" && opensBeforeResume[oid] != 0 {
			t.Fatal("a fully committed file was fetched again on resume")
		}
		opensBeforeResume[oid]++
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
	replaying = true
	manifest, err := stage.CaptureRevision(ctx, input)
	if err != nil || manifest.Entries != sources+1 || manifest.SourceFiles != sources-2 {
		t.Fatalf("manifest result %+v, %v", manifest, err)
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM revision_stage_files WHERE exclusion IS NOT NULL").Scan(&count); err != nil || count != 3 {
		t.Fatalf("unexpected excluded count: %d, %v", count, err)
	}
	body := "package test\nmarker_100\n"
	verified, err := stage.ReadSourceRange(ctx, RevisionSourceRangeRequest{Path: "lib/100.dart",
		FileSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(body))), End: int64(len(body))})
	if err != nil || string(verified.Data) != body {
		t.Fatalf("published bytes: %q, %v", verified.Data, err)
	}
}

func TestCaptureRevisionRejectsMissingText(t *testing.T) {
	for _, test := range []struct {
		name, body string
		missing    bool
	}{
		{"missing-blob", "int main() => 1;\n", true},
		{"lfs-pointer", "version https://git-lfs.github.com/spec/v1\noid sha256:" + strings.Repeat("b", 64) + "\nsize 1000\n", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			stage, err := sql.Open("sqlite", fixtureSQLiteURI(filepath.Join(t.TempDir(), "capture.db")))
			if err != nil {
				t.Fatal(err)
			}
			defer stage.Close()
			stage.SetMaxOpenConns(1)
			if _, err := stage.Exec("PRAGMA journal_mode=WAL"); err != nil {
				t.Fatal(err)
			}
			allow := func(context.Context, string) error { return nil }
			writer, err := OpenRevisionStage(ctx, stage, strings.Repeat("e", 64), allow)
			if err != nil {
				t.Fatal(err)
			}
			file, err := os.CreateTemp(t.TempDir(), "capture-proof")
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			oid := sha1.Sum(fmt.Appendf(nil, "blob %d\x00%s", len(test.body), test.body))
			capture := RevisionCaptureInput{
				Tree:  strings.NewReader(fmt.Sprintf("100644 blob %x %d\tlib/code.dart\x00", oid, len(test.body))),
				Proof: file, MaxFileBytes: 1 << 20, Authorize: allow, FinishTree: func() error { return nil },
				Open: func(context.Context, string) (io.ReadCloser, error) {
					if test.missing {
						return nil, inventory.ErrRevisionObjectMissing
					}
					return io.NopCloser(strings.NewReader(test.body)), nil
				},
			}
			if manifest, err := writer.CaptureRevision(ctx, capture); err == nil || manifest.Entries != 0 {
				t.Fatalf("incomplete source could be sealed: %+v %v", manifest, err)
			}
			if checkpoint, err := writer.Checkpoint(ctx); err != nil || checkpoint.Complete {
				t.Fatalf("incomplete source advanced the terminal checkpoint: %+v %v", checkpoint, err)
			}
		})
	}
}

func TestCaptureRevisionResumesPartialFile(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", fixtureSQLiteURI(filepath.Join(t.TempDir(), "partial.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA journal_mode=WAL"); err != nil {
		t.Fatal(err)
	}
	allow := func(context.Context, string) error { return nil }
	stage, err := OpenRevisionStage(ctx, db, strings.Repeat("e", 64), allow)
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.CreateTemp(t.TempDir(), "capture-proof")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	small := "int a = 1;\n"
	big := strings.Repeat("// Dart body extends beyond a single SQLite commit batch. abcdefghijk\n", 80000)
	smallOID := fmt.Sprintf("%x", sha1.Sum(fmt.Appendf(nil, "blob %d\x00%s", len(small), small)))
	bigOID := fmt.Sprintf("%x", sha1.Sum(fmt.Appendf(nil, "blob %d\x00%s", len(big), big)))
	tree := fmt.Sprintf("100644 blob %s %d\ta.dart\x00100644 blob %s %d\tb.dart\x00", smallOID, len(small), bigOID, len(big))
	openBig := func(_ context.Context, oid string) (io.ReadCloser, error) {
		if oid == bigOID {
			return io.NopCloser(strings.NewReader(big)), nil
		}
		return nil, fmt.Errorf("only the unfinished file may reopen, got %s", oid)
	}
	stop := errors.New("test stops in the middle of a file")
	capture := RevisionCaptureInput{Tree: strings.NewReader(tree), Proof: file, MaxFileBytes: 8 << 20,
		Authorize: allow, FinishTree: func() error { return nil }, Progress: func(RevisionCaptureProgress) error { return stop },
		Open: func(ctx context.Context, oid string) (io.ReadCloser, error) {
			if oid == smallOID {
				return io.NopCloser(strings.NewReader(small)), nil
			}
			return openBig(ctx, oid)
		}}
	if _, err := stage.CaptureRevision(ctx, capture); !errors.Is(err, stop) {
		t.Fatalf("pause did not reach partial file: %v", err)
	}
	checkpoint, err := stage.Checkpoint(ctx)
	if err != nil || checkpoint.CompletedFiles != 1 || checkpoint.NextOffset <= 0 || checkpoint.Complete {
		t.Fatalf("unexpected partial checkpoint: %+v %v", checkpoint, err)
	}
	capture.Tree, capture.Open, capture.Progress = strings.NewReader(tree), openBig, nil
	manifest, err := stage.CaptureRevision(ctx, capture)
	if err != nil || manifest.SourceFiles != 2 || manifest.SourceBytes != int64(len(small)+len(big)) {
		t.Fatalf("resume changed the manifest: %+v %v", manifest, err)
	}
	capture.Tree = strings.NewReader(tree)
	capture.Open = func(context.Context, string) (io.ReadCloser, error) {
		return nil, errors.New("complete source was reopened")
	}
	replayed, err := stage.CaptureRevision(ctx, capture)
	if err != nil || replayed != manifest {
		t.Fatalf("completed draft replay changed manifest: %+v %v", replayed, err)
	}
}

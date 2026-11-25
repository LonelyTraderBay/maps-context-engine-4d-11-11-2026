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

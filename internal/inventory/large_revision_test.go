package inventory

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"reflect"
	"strings"
	"testing"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/policy"
)

func TestLargeInventoryPreservesGitIdentity(t *testing.T) {
	ctx := context.Background()
	first := strings.Repeat("a", 40)
	second := strings.Repeat("b", 40)
	third := strings.Repeat("c", 40)
	fourth := strings.Repeat("d", 40)
	// ls-tree -r -l -z uses a tab only to delimit metadata and the raw name.
	tree := "100644 blob " + first + "       12\tdư liệu/a.dart\x00" +
		"100755 blob " + second + "        4\texec\x00" +
		"120000 blob " + third + "       10\tlink\x00" +
		"160000 commit " + fourth + "        -\tdependency\x00" +
		"100644 blob " + first + "       12\tdir/tab\tname.dart\x00" +
		"100644 blob " + second + "        4\tdir/Case.dart\x00" +
		"100644 blob " + third + "       10\tdir/case.dart\x00"
	want := []RevisionTreeEntry{
		{Sequence: 1, Path: "dư liệu/a.dart", ObjectID: first, Mode: "100644", Size: 12},
		{Sequence: 2, Path: "exec", ObjectID: second, Mode: "100755", Size: 4},
		{Sequence: 3, Path: "link", ObjectID: third, Mode: "120000", Size: 10},
		{Sequence: 4, Path: "dependency", ObjectID: fourth, Mode: "160000", Size: -1},
		{Sequence: 5, Path: "dir/tab\tname.dart", ObjectID: first, Mode: "100644", Size: 12},
		{Sequence: 6, Path: "dir/Case.dart", ObjectID: second, Mode: "100644", Size: 4},
		{Sequence: 7, Path: "dir/case.dart", ObjectID: third, Mode: "100644", Size: 10},
	}
	for _, limit := range []int{1, 2, 4} {
		reader := NewRevisionTreeReader(strings.NewReader(tree))
		var got []RevisionTreeEntry
		for {
			page, err := reader.ReadPage(ctx, limit)
			if err != nil {
				t.Fatal(err)
			}
			if len(page.Entries) > limit {
				t.Fatalf("page has %d entries, limit %d", len(page.Entries), limit)
			}
			got = append(got, page.Entries...)
			if page.Complete {
				break
			}
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("page limit %d: got %#v, want %#v", limit, got, want)
		}

		resumed := NewRevisionTreeReader(strings.NewReader(tree))
		if err := resumed.ResumeAfter(ctx, want[2]); err != nil {
			t.Fatal(err)
		}
		page, err := resumed.ReadPage(ctx, 2)
		if err != nil || !reflect.DeepEqual(page.Entries, want[3:5]) {
			t.Fatalf("resume: %#v, %v", page, err)
		}
	}
	changed := NewRevisionTreeReader(strings.NewReader(tree))
	checkpoint := want[2]
	checkpoint.ObjectID = second
	if err := changed.ResumeAfter(ctx, checkpoint); !errors.Is(err, ErrRevisionTreeChanged) {
		t.Fatalf("changed checkpoint: %v", err)
	}
}

func TestLargeInventoryRejectsIncompleteGitRecords(t *testing.T) {
	oid := strings.Repeat("a", 40)
	for _, record := range []string{
		"100644 blob " + oid + " 1\tpartial.dart",
		"100644 blob " + oid + " -\tinvalid.dart\x00",
		"160000 blob " + oid + " 1\twrong-mode\x00",
		"100644 blob " + oid + " 1\t" + strings.Repeat("a", 20<<10) + "\x00",
	} {
		reader := NewRevisionTreeReader(strings.NewReader(record))
		page, err := reader.ReadPage(context.Background(), 1)
		if err == nil || page.Complete || len(page.Entries) != 0 {
			t.Fatalf("accepted incomplete record: %#v, %v", page, err)
		}
	}
}

func TestLargeRevisionBlobVerifiesBytesAndPolicy(t *testing.T) {
	ctx := context.Background()
	scanner, err := policy.NewScanner(128)
	if err != nil {
		t.Fatal(err)
	}
	proof := func(body string) RevisionTreeEntry {
		oid := sha1.Sum([]byte(fmt.Sprintf("blob %d\x00%s", len(body), body)))
		return RevisionTreeEntry{Sequence: 1, Path: "flutter/lib/a.g.dart", ObjectID: fmt.Sprintf("%x", oid), Mode: "100644", Size: int64(len(body))}
	}
	allow := func(context.Context, string) error { return nil }

	raw := "hé\r\nvoid main() {}"
	entry := proof(raw)
	openRaw := func(context.Context, string) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(raw)), nil
	}
	retained, err := ReadRevisionBlob(ctx, entry, 128, scanner, allow, openRaw)
	if err != nil || string(retained.Bytes) != raw || retained.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(raw))) {
		t.Fatalf("verified content: %#v, %v", retained, err)
	}
	openOther := func(context.Context, string) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(strings.Replace(raw, "main", "noop", 1))), nil
	}
	if _, err := ReadRevisionBlob(ctx, entry, 128, scanner, allow, openOther); !errors.Is(err, ErrRevisionBlobChanged) {
		t.Fatalf("different byte sequence: %v", err)
	}
	if _, err := ReadRevisionBlob(ctx, entry, 2, scanner, allow, func(context.Context, string) (io.ReadCloser, error) {
		t.Fatal("size was not checked before open")
		return nil, nil
	}); !errors.Is(err, policy.ErrContentLimit) {
		t.Fatalf("limited body: %v", err)
	}
	denied := entry
	denied.Path = ".env"
	if _, err := ReadRevisionBlob(ctx, denied, 128, scanner, allow, func(context.Context, string) (io.ReadCloser, error) {
		t.Fatal("denied path was opened")
		return nil, nil
	}); !errors.Is(err, policy.ErrDeniedPath) {
		t.Fatalf("denied path: %v", err)
	}
	binary := "data\x00"
	if _, err := ReadRevisionBlob(ctx, proof(binary), 128, scanner, allow, func(context.Context, string) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(binary)), nil
	}); !errors.Is(err, policy.ErrInvalidText) {
		t.Fatalf("binary source: %v", err)
	}
	if blob, err := ReadRevisionBlob(ctx, entry, 128, scanner, allow, func(context.Context, string) (io.ReadCloser, error) {
		return nil, fs.ErrNotExist
	}); !errors.Is(err, fs.ErrNotExist) || blob.Bytes != nil {
		t.Fatalf("missing Git object: %#v, %v", blob, err)
	}
	allowedOnce := false
	if _, err := ReadRevisionBlob(ctx, entry, 128, scanner, func(context.Context, string) error {
		if allowedOnce {
			return policy.ErrDeniedPath
		}
		allowedOnce = true
		return nil
	}, openRaw); !errors.Is(err, policy.ErrDeniedPath) {
		t.Fatalf("authority revocation: %v", err)
	}
}

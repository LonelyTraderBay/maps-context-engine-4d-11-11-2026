package inventory

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestRevisionBlobBatchRejectsWrongFrame(t *testing.T) {
	ctx := context.Background()
	a, b := strings.Repeat("a", 40), strings.Repeat("b", 40)
	var sent strings.Builder
	long := a + " blob " + strings.Repeat("1", 1024) + "\n"
	for _, input := range []string{b + " blob 3\nabc\n", a + " commit 3\nabc\n", long} {
		batch := NewRevisionBlobBatch(&sent, strings.NewReader(input))
		if _, err := batch.Open(ctx, a); !errors.Is(err, ErrRevisionBlobChanged) {
			t.Fatalf("wrong frame admitted: %v", err)
		}
		if _, err := batch.Open(ctx, a); !errors.Is(err, ErrRevisionBlobChanged) {
			t.Fatalf("failed stream restarted: %v", err)
		}
	}
	batch := NewRevisionBlobBatch(&sent, strings.NewReader(a+" missing\n"+b+" blob 3\nx\ny\n"))
	if _, err := batch.Open(ctx, a); !errors.Is(err, ErrRevisionObjectMissing) {
		t.Fatalf("missing result: %v", err)
	}
	source, err := batch.Open(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := batch.Open(ctx, a); !errors.Is(err, ErrRevisionInput) {
		t.Fatalf("stream permitted overlapping readers: %v", err)
	}
	raw, err := io.ReadAll(source)
	if err != nil || string(raw) != "x\ny" {
		t.Fatalf("wrong raw body %q: %v", raw, err)
	}
	if err := source.Close(); err != nil {
		t.Fatal(err)
	}
	truncated := NewRevisionBlobBatch(&sent, strings.NewReader(a+" blob 8\nnot all"))
	source, err = truncated.Open(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadAll(source); !errors.Is(err, ErrRevisionBlobChanged) {
		t.Fatalf("short stream: %v", err)
	}
	if err := source.Close(); !errors.Is(err, ErrRevisionBlobChanged) {
		t.Fatalf("short close: %v", err)
	}
	invalidEnd := NewRevisionBlobBatch(&sent, strings.NewReader(a+" blob 3\nabcX"))
	source, err = invalidEnd.Open(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadAll(source); err != nil {
		t.Fatal(err)
	}
	if err := source.Close(); !errors.Is(err, ErrRevisionBlobChanged) {
		t.Fatalf("wrong delimiter: %v", err)
	}
}

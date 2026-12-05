package inventory

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/policy"
)

func TestRevisionBlobStreamsAuthenticatedRanges(t *testing.T) {
	ctx := context.Background()
	allowed := func(ctx context.Context, _ string) error { return ctx.Err() }
	const chunkSize = 1 << 20
	data := bytes.Repeat([]byte("Dart fixture source\n"), 500000)
	identity := func(bytes []byte) RevisionTreeEntry {
		git := sha1.New()
		_, _ = fmt.Fprintf(git, "blob %d\x00", len(bytes))
		_, _ = git.Write(bytes)
		return RevisionTreeEntry{Sequence: 1, Path: "source.dart", ObjectID: fmt.Sprintf("%x", git.Sum(nil)), Mode: "100644", Size: int64(len(bytes))}
	}
	scanner, err := policy.NewScanner(32 << 20)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name           string
		source, replay []byte
		want           error
		published      int
	}{
		{"intact", data, data, nil, len(data)},
		{"changed", data, append(bytes.Clone(data[:len(data)-1]), 'x'), ErrRevisionBlobChanged, len(data) / chunkSize * chunkSize},
		{"blocked", []byte("api_key = zzzzzzzzzzzzzzzzzzzzz\n"), nil, policy.ErrSecretBlocked, 0},
		{"empty", nil, nil, nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry := identity(tc.source)
			proof, err := os.OpenFile(filepath.Join(t.TempDir(), "chunks.sha256"), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
			if err != nil {
				t.Fatal(err)
			}
			defer proof.Close()
			var calls, processed int
			desiredHash := fmt.Sprintf("%x", sha256.Sum256(tc.source))
			open := func(_ context.Context, oid string) (io.ReadCloser, error) {
				if oid != entry.ObjectID {
					t.Fatal("unexpected Git identity")
				}
				calls++
				if calls == 1 {
					return io.NopCloser(bytes.NewReader(tc.source)), nil
				}
				return io.NopCloser(bytes.NewReader(tc.replay)), nil
			}
			err = StreamRevisionBlob(ctx, entry, 32<<20, scanner, allowed, open, proof,
				func(hash string, offset int64, rangeBytes []byte) error {
					if hash != desiredHash || offset != int64(processed) || len(rangeBytes) > chunkSize ||
						!bytes.Equal(rangeBytes, tc.source[processed:processed+len(rangeBytes)]) {
						t.Fatal("returned unauthenticated or oversized source range")
					}
					processed += len(rangeBytes)
					return nil
				})
			if !errors.Is(err, tc.want) || processed != tc.published {
				t.Fatalf("stream %s: processed=%d calls=%d err=%v", tc.name, processed, calls, err)
			}
			info, err := proof.Stat()
			if err != nil || info.Size() > int64(((len(tc.source)+chunkSize-1)/chunkSize)*sha256.Size) {
				t.Fatalf("spool stored more than SHA-256 metadata: %v, %v", info, err)
			}
		})
	}
}

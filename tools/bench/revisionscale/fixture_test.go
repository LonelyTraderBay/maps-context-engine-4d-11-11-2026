package revisionscale

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestFixtureReproducibleAndExact(t *testing.T) {
	const volume = 4_321
	const files = 17
	first := t.TempDir()
	ctx := context.Background()
	result, err := Write(ctx, first, volume, files, 250611)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := Write(ctx, t.TempDir(), volume, files, 250611)
	if err != nil || !slices.Equal(result, replay) || len(result) != files {
		t.Fatalf("fixture did not reproduce %d files: %v", files, err)
	}
	seen := make(map[string]bool, files)
	var total int64
	for _, file := range result {
		body, err := os.ReadFile(filepath.Join(first, filepath.FromSlash(file.Path)))
		if err != nil {
			t.Fatal(err)
		}
		if got := bytes.Index(body, []byte(file.Marker)); int64(got) != file.MarkerStart ||
			file.SHA256 != fmt.Sprintf("%x", sha256.Sum256(body)) ||
			file.Bytes != int64(len(body)) || file.Lines != int64(bytes.Count(body, []byte{'\n'})) || seen[file.SHA256] {
			t.Fatalf("fixture oracle mismatch: %+v", file)
		}
		seen[file.SHA256] = true
		total += file.Bytes
	}
	if total != volume {
		t.Fatalf("fixture wrote %d bytes", total)
	}
	if _, err := Write(ctx, first, volume, files, 250611); err == nil {
		t.Fatal("existing fixture was unexpectedly writable")
	}
}

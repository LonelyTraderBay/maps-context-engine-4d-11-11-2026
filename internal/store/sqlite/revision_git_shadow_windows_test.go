package sqlite

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/paths"
)

func TestWindowsGitObjectShadowConfinesInput(t *testing.T) {
	tmp := t.TempDir()
	metadata := filepath.Join(tmp, "source")
	objectDir := filepath.Join(metadata, "objects")
	if err := os.MkdirAll(filepath.Join(objectDir, "ab"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(objectDir, "info"), 0700); err != nil {
		t.Fatal(err)
	}
	loose := "cdefcdefcdefcdefcdefcdefcdefcdefcdefcd"
	if err := os.WriteFile(filepath.Join(objectDir, "ab", loose), []byte("object"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(metadata, "config"), []byte("untrusted config"), 0600); err != nil {
		t.Fatal(err)
	}
	alternate := filepath.Join(objectDir, "info", "alternates")
	if err := os.WriteFile(alternate, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	common, err := paths.OpenRoot(metadata)
	if err != nil {
		t.Fatal(err)
	}
	defer common.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	destination := windowsTestControl(t, "")
	if _, err := copyWindowsGitObjectShadow(ctx, common, destination, 1<<20); !errors.Is(err, ErrGitObjectAuthority) {
		t.Fatalf("accepted alternate objects: %v", err)
	}
	if err := os.Remove(alternate); err != nil {
		t.Fatal(err)
	}
	destination = windowsTestControl(t, "")
	if _, err := copyWindowsGitObjectShadow(ctx, common, destination, 3); !errors.Is(err, ErrStateLimit) {
		t.Fatalf("source copy ignored byte quota: %v", err)
	}
	destination = windowsTestControl(t, "")
	copied, err := copyWindowsGitObjectShadow(ctx, common, destination, 1<<20)
	if err != nil || copied != 6 {
		t.Fatalf("copy result: %d, %v", copied, err)
	}
	root, err := destination.control.CanonicalPath()
	if err != nil {
		t.Fatal(err)
	}
	actual, err := os.ReadFile(filepath.Join(root, "objects", "ab", loose))
	if err != nil || string(actual) != "object" {
		t.Fatalf("missing approved loose object: %q, %v", actual, err)
	}
	config, err := os.ReadFile(filepath.Join(root, "config"))
	if err != nil || string(config) != "[core]\nrepositoryformatversion = 0\nbare = true\n" {
		t.Fatalf("unexpected injected repository config: %q, %v", config, err)
	}
}

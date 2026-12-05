//go:build windows

package paths

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsImmutableRegularDeniesConcurrentWriters(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "stage.db")
	if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	writer, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if file, err := root.OpenImmutableRegular("stage.db"); !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		if file != nil {
			_ = file.Close()
		}
		_ = writer.Close()
		t.Fatalf("opened a file with an existing writer: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	file, err := root.OpenImmutableRegular("stage.db")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if body, err := os.ReadFile(path); err != nil || string(body) != "fixture" {
		t.Fatalf("other read refused: %v", err)
	}
	if writer, err := os.OpenFile(path, os.O_WRONLY, 0); !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		if writer != nil {
			_ = writer.Close()
		}
		t.Fatalf("write handle admitted: %v", err)
	}
	if err := os.Rename(path, filepath.Join(dir, "replacement.db")); err == nil {
		t.Fatal("renamed the immutable open file")
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if writer, err := os.OpenFile(path, os.O_WRONLY, 0); err != nil {
		t.Fatalf("write should work after immutable handle closes: %v", err)
	} else {
		_ = writer.Close()
	}
}

func TestApprovedWindowsToolPinsHardLinkedExecutable(t *testing.T) {
	base := t.TempDir()
	name := filepath.Join(base, "tool.exe")
	alias := filepath.Join(base, "alias.exe")
	if err := os.WriteFile(name, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(name, alias); err != nil {
		t.Fatal(err)
	}
	root, err := OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if f, err := root.OpenImmutableRegular("tool.exe"); !errors.Is(err, ErrHardLinked) {
		if f != nil {
			_ = f.Close()
		}
		t.Fatalf("source path accepted hardlink: %v", err)
	}
	pinned, err := root.OpenImmutableExecutable("tool.exe")
	if err != nil {
		t.Fatal(err)
	}
	defer pinned.Close()
	if f, err := os.OpenFile(alias, os.O_WRONLY, 0); err == nil {
		_ = f.Close()
		t.Fatal("writer admitted through a hard link")
	}
}

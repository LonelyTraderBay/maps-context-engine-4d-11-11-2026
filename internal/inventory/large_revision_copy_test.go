package inventory

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/policy"
)

func TestLargeInventoryMatchesVittradeCopy(t *testing.T) {
	repo, oracleFile := os.Getenv("MCE4D_XL01_COPY"), os.Getenv("MCE4D_XL01_ORACLE")
	if repo == "" || oracleFile == "" {
		t.Skip("requires the isolated Vittrade copy and independent oracle")
	}
	if !filepath.IsAbs(repo) || !filepath.IsAbs(oracleFile) {
		t.Fatal("fixture paths must be absolute")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	git := func(args ...string) *exec.Cmd {
		base := []string{"--no-optional-locks", "--no-replace-objects", "--no-lazy-fetch", "-C", repo}
		cmd := exec.CommandContext(ctx, "git", append(base, args...)...)
		cmd.Env = append(cmd.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_COUNT=0", "GIT_TERMINAL_PROMPT=0")
		return cmd
	}
	const revision = "1814ac67548595121026d86cb02d2d61cdb005af"
	head, err := git("rev-parse", "HEAD").Output()
	if err != nil || strings.TrimSpace(string(head)) != revision {
		t.Fatalf("unexpected fixture revision: %v", err)
	}
	tree := git("ls-tree", "--full-tree", "-rlz", revision)
	treeOutput, err := tree.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := tree.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		_ = tree.Wait()
	}()
	entries := NewRevisionTreeReader(treeOutput)

	oracle, err := os.Open(oracleFile)
	if err != nil {
		t.Fatal(err)
	}
	defer oracle.Close()
	lines := bufio.NewScanner(oracle)

	batch := git("cat-file", "--batch")
	w, err := batch.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	r, err := batch.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := batch.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		_ = batch.Wait()
	}()
	defer w.Close()
	blobOutput := bufio.NewReader(r)
	openBlob := func(ctx context.Context, oid string) (io.ReadCloser, error) {
		if _, err := fmt.Fprintln(w, oid); err != nil {
			return nil, err
		}
		header, err := blobOutput.ReadString('\n')
		if err != nil {
			return nil, err
		}
		fields := strings.Fields(header)
		if len(fields) != 3 || fields[0] != oid || fields[1] != "blob" {
			return nil, fmt.Errorf("unexpected batch object header")
		}
		n, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("unexpected batch object size")
		}
		return &testGitBlob{Reader: io.LimitReader(blobOutput, n), output: blobOutput}, nil
	}

	scanner, err := policy.NewScanner(1 << 20)
	if err != nil {
		t.Fatal(err)
	}
	fileCount, readCount, pathBlocked, contentBlocked := 0, 0, 0, 0
	dartBytes := int64(0)
	for {
		page, err := entries.ReadPage(ctx, 127)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range page.Entries {
			if !lines.Scan() {
				t.Fatalf("Git tree exceeds independent oracle at item %d", fileCount+1)
			}
			var want struct {
				Path   string `json:"path"`
				Mode   string `json:"mode"`
				OID    string `json:"oid"`
				Bytes  int64  `json:"bytes"`
				SHA256 string `json:"sha256"`
			}
			if err := json.Unmarshal(lines.Bytes(), &want); err != nil {
				t.Fatal(err)
			}
			if entry.Path != want.Path || entry.ObjectID != want.OID || entry.Mode != want.Mode || entry.Size != want.Bytes {
				t.Fatalf("independent oracle mismatch at entry %d", entry.Sequence)
			}
			fileCount++
			if strings.HasSuffix(entry.Path, ".dart") {
				blob, err := ReadRevisionBlob(ctx, entry, 1<<20, scanner, func(_ context.Context, name string) error {
					if name != want.Path {
						return policy.ErrDeniedPath
					}
					return nil
				}, openBlob)
				dartBytes += entry.Size
				if errors.Is(err, policy.ErrSecretBlocked) || errors.Is(err, policy.ErrDeniedPath) {
					if blob.Bytes != nil || blob.SHA256 != "" {
						t.Fatalf("policy-blocked entry %d returned content", entry.Sequence)
					}
					if errors.Is(err, policy.ErrSecretBlocked) {
						contentBlocked++
					} else {
						pathBlocked++
					}
					continue
				}
				if err != nil || blob.SHA256 != want.SHA256 || len(blob.Bytes) != int(want.Bytes) {
					t.Fatalf("Dart blob %d: %v, hash matches: %t", entry.Sequence, err, blob.SHA256 == want.SHA256)
				}
				readCount++
			}
		}
		if page.Complete {
			break
		}
	}
	if lines.Scan() || lines.Err() != nil || fileCount != 4182 || readCount+contentBlocked+pathBlocked != 3624 || dartBytes != 26193162 {
		t.Fatalf("unexpected oracle totals: %d paths, %d Dart blobs, %d Dart bytes", fileCount, readCount, dartBytes)
	}
	if err := tree.Wait(); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := batch.Wait(); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d Git paths match the independent oracle across bounded pages. Dart: %d admitted and hash-checked, %d blocked by content policy, %d blocked by path policy, %d bytes total.", fileCount, readCount, contentBlocked, pathBlocked, dartBytes)
}

type testGitBlob struct {
	io.Reader
	output *bufio.Reader
}

func (r *testGitBlob) Close() error {
	newline, err := r.output.ReadByte()
	if err != nil {
		return err
	}
	if newline != '\n' {
		return fmt.Errorf("missing Git batch record terminator")
	}
	return nil
}

func TestLargeInventoryPinnedAcrossHeadChange(t *testing.T) {
	source := os.Getenv("MCE4D_XL01_COPY")
	if source == "" {
		t.Skip("requires the isolated Vittrade copy")
	}
	if !filepath.IsAbs(source) {
		t.Fatal("fixture path must be absolute")
	}
	scratch := filepath.Join(t.TempDir(), "git")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	git := func(dir string, args ...string) *exec.Cmd {
		args = append([]string{"--no-optional-locks", "--no-replace-objects", "--no-lazy-fetch", "-C", dir}, args...)
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Env = append(cmd.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_COUNT=0", "GIT_TERMINAL_PROMPT=0")
		return cmd
	}
	if err := git(filepath.Dir(scratch), "clone", "--shared", "--no-checkout", "--no-recurse-submodules", "--", source, scratch).Run(); err != nil {
		t.Fatal(err)
	}
	const revision = "1814ac67548595121026d86cb02d2d61cdb005af"
	ancestor, err := git(scratch, "rev-parse", revision+"^").Output()
	if err != nil || strings.TrimSpace(string(ancestor)) == revision {
		t.Fatalf("fixture requires a distinct parent commit: %v", err)
	}
	originalOutput, err := git(scratch, "ls-tree", "--full-tree", "-rlz", revision).Output()
	if err != nil {
		t.Fatal(err)
	}
	before := NewRevisionTreeReader(strings.NewReader(string(originalOutput)))
	page, err := before.ReadPage(ctx, 127)
	if err != nil || len(page.Entries) != 127 {
		t.Fatalf("original tree page: %v", err)
	}
	checkpoint := page.Entries[len(page.Entries)-1]

	if err := git(scratch, "update-ref", "--no-deref", "HEAD", strings.TrimSpace(string(ancestor))).Run(); err != nil {
		t.Fatal(err)
	}
	head, err := git(scratch, "rev-parse", "HEAD").Output()
	if err != nil || strings.TrimSpace(string(head)) != strings.TrimSpace(string(ancestor)) {
		t.Fatalf("test HEAD did not change: %v", err)
	}
	afterMoveOutput, err := git(scratch, "ls-tree", "--full-tree", "-rlz", revision).Output()
	if err != nil || string(afterMoveOutput) != string(originalOutput) {
		t.Fatalf("explicit revision changed when HEAD moved: %v", err)
	}
	afterMove := NewRevisionTreeReader(strings.NewReader(string(afterMoveOutput)))
	if err := afterMove.ResumeAfter(ctx, checkpoint); err != nil {
		t.Fatal(err)
	}
	actual, err := afterMove.ReadPage(ctx, 1)
	want, originalErr := before.ReadPage(ctx, 1)
	if err != nil || originalErr != nil || len(want.Entries) != 1 || len(actual.Entries) != 1 || actual.Entries[0] != want.Entries[0] {
		t.Fatalf("resume after moving HEAD: got %#v, want %#v, errors %v and %v", actual, want, err, originalErr)
	}
}

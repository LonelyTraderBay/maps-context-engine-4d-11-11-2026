package integration

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/compose"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/inventory"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/model"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/policy"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/runtime"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/store/sqlite"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/store/sqlite/index"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type windowsRevisionFixture struct {
	bin, root, target, worktree, profile, second, secondProfile string
	copies                                                      []windowsRevisionTestBinding
}

type windowsRevisionTestBinding struct{ worktree, profile string }

func TestLargeRevisionOwner(t *testing.T) {
	testWindowsPackagedProfile(t, func(ctx context.Context, f windowsRevisionFixture) {
		testWindowsLargeRevisionOwner(t, ctx, f.root, f.worktree, f.profile)
	})
}

func TestLargePublicationRejectsSupersededDraft(t *testing.T) {
	testWindowsPackagedProfile(t, func(ctx context.Context, f windowsRevisionFixture) {
		t.Setenv("MCE4D_WINDOWS_ROLE_IPC", "1")
		request := sqlite.WindowsRevisionRequest{Installation: f.root, Worktree: f.worktree, Profile: f.profile,
			Revision: strings.Repeat("1", 40), MaxDatabaseBytes: 20 << 20}
		build := revisionFixtureBuilder(ctx, []revisionFixtureSource{{"source.dart", []byte("int x = 1;\n")}})
		original, err := sqlite.RunWindowsRevisionPublication(ctx, request, build)
		if err != nil {
			t.Fatal(err)
		}
		stale := request
		stale.Revision = strings.Repeat("2", 40)
		paused := errors.New("paused after durable checkpoint")
		if _, err := sqlite.RunWindowsRevisionPublication(ctx, stale, func(scope sqlite.WindowsRevisionBuildScope) (index.RevisionManifest, error) {
			manifest, err := build(scope)
			return manifest, errors.Join(err, paused)
		}); !errors.Is(err, paused) {
			t.Fatal(err)
		}
		newer := request
		newer.Revision = strings.Repeat("3", 40)
		active, err := sqlite.RunWindowsRevisionPublication(ctx, newer, build)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := sqlite.RunWindowsRevisionPublication(ctx, stale, build); !errors.Is(err, sqlite.ErrRevisionDraftSuperseded) {
			t.Fatalf("a stopped draft did not reject the newer publication: %v", err)
		}
		_, err = sqlite.ReadWindowsPublishedRevision(ctx, f.root, f.worktree, f.profile,
			func(p sqlite.WindowsRevisionPublication, _ *index.RevisionStage) error {
				if p.Generation != active.Generation {
					return errors.New("superseded draft changed the active head")
				}
				return nil
			})
		if err != nil {
			t.Fatal(err)
		}
		reselected, err := sqlite.RunWindowsRevisionPublication(ctx, request, build)
		if err != nil || reselected.Generation != original.Generation {
			t.Fatalf("explicit selection of a previously published revision failed: %+v %v", reselected, err)
		}
	})
}

func TestLargeReadMissingProofRequiresRecovery(t *testing.T) {
	testWindowsPackagedProfile(t, func(ctx context.Context, f windowsRevisionFixture) {
		t.Setenv("MCE4D_WINDOWS_ROLE_IPC", "1")
		request := sqlite.WindowsRevisionRequest{Installation: f.root, Worktree: f.worktree, Profile: f.profile,
			Revision: strings.Repeat("4", 40), MaxDatabaseBytes: 20 << 20}
		published, err := sqlite.RunWindowsRevisionPublication(ctx, request,
			revisionFixtureBuilder(ctx, []revisionFixtureSource{{"source.dart", []byte("int x = 1;\n")}}))
		if err != nil {
			t.Fatal(err)
		}
		data := filepath.Join(f.root, "control", "worktrees", f.worktree, "revision-"+f.profile, "job-"+published.Job, "data")
		proof := filepath.Join(data, "revision.proof")
		held := filepath.Join(data, "fixture-held.proof")
		if err := os.Rename(proof, held); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := os.Rename(held, proof); err != nil {
				t.Error(err)
			}
		}()
		_, closeInspection, err := compose.OpenWindowsInspection(ctx, f.root, "", f.worktree, f.profile, 4)
		if closeInspection != nil {
			_ = closeInspection()
		}
		if !errors.Is(err, sqlite.ErrStoreRecoveryRequired) {
			t.Errorf("CLI/MCP opening an active head with no proof: %v", err)
		}
		_, closeExplorer, err := compose.OpenWindowsExplorer(ctx, f.root, "", f.worktree, f.profile, 4)
		if closeExplorer != nil {
			_ = closeExplorer()
		}
		if !errors.Is(err, sqlite.ErrStoreRecoveryRequired) {
			t.Errorf("Explorer opening an active head with no proof: %v", err)
		}
		request.Revision = strings.Repeat("5", 40)
		cold, err := sqlite.RunWindowsRevisionPublication(ctx, request,
			revisionFixtureBuilder(ctx, []revisionFixtureSource{{"other.dart", []byte("int y = 2;\n")}}))
		if err != nil || cold.Generation == published.Generation {
			t.Fatalf("independent cold build incorrectly attempted to open the old proof: %+v %v", cold, err)
		}
	})
}

func testWindowsLargeRevisionOwner(t *testing.T, ctx context.Context, root, worktree, profile string) {
	t.Helper()
	t.Setenv("MCE4D_WINDOWS_ROLE_IPC", "1")
	body := []byte("package fixture\n")
	fileHash := fmt.Sprintf("%x", sha256.Sum256(body))
	path := "fixture.go"
	read := func(want string) (sqlite.WindowsRevisionReadVolume, error) {
		return sqlite.ReadWindowsPublishedRevision(ctx, root, worktree, profile, func(p sqlite.WindowsRevisionPublication, stage *index.RevisionStage) error {
			if p.Revision != want || p.Manifest.Entries != 1 {
				return fmt.Errorf("wrong publication metadata: %+v", p)
			}
			data, err := stage.ReadSourceRange(ctx, index.RevisionSourceRangeRequest{Path: path, FileSHA256: fileHash, Start: 0, End: 7})
			if err != nil || string(data.Data) != "package" {
				return fmt.Errorf("bad published bytes: %q, %w", data.Data, err)
			}
			return nil
		})
	}
	revision := strings.Repeat("1", 40)
	if _, err := read(revision); !errors.Is(err, sqlite.ErrRevisionNotPublished) {
		t.Fatalf("reader saw an unpublished revision: %v", err)
	}
	calls := 0
	build := func(scope sqlite.WindowsRevisionBuildScope) (index.RevisionManifest, error) {
		calls++
		manifest := sha256.New()
		encoder := json.NewEncoder(manifest)
		if err := encoder.Encode([]any{1, scope.Digest}); err != nil {
			return index.RevisionManifest{}, err
		}
		if err := encoder.Encode([]any{1, path, len(body), fileHash, ""}); err != nil {
			return index.RevisionManifest{}, err
		}
		expected := index.RevisionManifest{Digest: fmt.Sprintf("%x", manifest.Sum(nil)), Entries: 1, SourceFiles: 1, SourceBytes: int64(len(body))}
		err := scope.Stage.CommitBatch(ctx, index.RevisionStageBatch{Number: 1, Complete: true, Parts: []index.RevisionStagePart{
			{Entry: 1, Path: path, FileSize: int64(len(body)), FileSHA256: fileHash, Data: body},
		}})
		return expected, err
	}
	request := sqlite.WindowsRevisionRequest{Installation: root, Worktree: worktree, Profile: profile, Revision: revision, MaxDatabaseBytes: 32 << 20}
	published, err := sqlite.RunWindowsRevisionPublication(ctx, request, build)
	if err != nil || calls != 1 || published.Revision != revision || published.Reused {
		t.Fatalf("first publication: %+v, %v, builds=%d", published, err, calls)
	}
	repeated, err := sqlite.RunWindowsRevisionPublication(ctx, request, build)
	if err != nil || calls != 1 || !repeated.Reused || repeated.Generation != published.Generation {
		t.Fatalf("verified reuse: %+v, %v, builds=%d", repeated, err, calls)
	}
	volume, err := read(revision)
	if err != nil || volume.DatabaseBytes < 1 || volume.ProofBytes < 1 {
		t.Fatalf("verified range: %+v, %v", volume, err)
	}
	request.Revision = strings.Repeat("2", 40)
	stopped := errors.New("fixture paused after commit")
	if _, err := sqlite.RunWindowsRevisionPublication(ctx, request, func(scope sqlite.WindowsRevisionBuildScope) (index.RevisionManifest, error) {
		manifest, err := build(scope)
		return manifest, errors.Join(err, stopped)
	}); !errors.Is(err, stopped) {
		t.Fatalf("staging stop: %v", err)
	}
	if _, err := read(revision); err != nil {
		t.Fatalf("old head changed after a stopped draft: %v", err)
	}
	next, err := sqlite.RunWindowsRevisionPublication(ctx, request, func(scope sqlite.WindowsRevisionBuildScope) (index.RevisionManifest, error) {
		checkpoint, err := scope.Stage.Checkpoint(ctx)
		if err != nil || !checkpoint.Complete || checkpoint.Batches != 1 {
			return index.RevisionManifest{}, fmt.Errorf("committed draft was not recovered: %+v, %w", checkpoint, err)
		}
		return build(scope)
	})
	if err != nil || next.Generation == published.Generation || next.Revision != request.Revision {
		t.Fatalf("resumed publication: %+v, %v", next, err)
	}
	if _, err := read(request.Revision); err != nil {
		t.Fatal(err)
	}
	t.Logf("large revision owner: committed draft recovered; publication reused; scoped disk read SQLite=%d proof=%d", volume.DatabaseBytes, volume.ProofBytes)
}

func TestLargePublicationCrashBoundaries(t *testing.T) {
	testWindowsPackagedProfile(t, func(ctx context.Context, f windowsRevisionFixture) {
		child := func(revision, point, checkpoint string) sqlite.WindowsRevisionPublication {
			t.Helper()
			cmd := exec.CommandContext(ctx, filepath.Join(f.bin, "journal.test.exe"), "-test.run=^TestWindowsLargeRevisionCrashWorker$")
			cmd.Env = append(os.Environ(), "MCE4D_WIN_LARGE_CRASH_ROOT="+f.root, "MCE4D_WIN_LARGE_CRASH_WORKTREE="+f.worktree,
				"MCE4D_WIN_LARGE_CRASH_PROFILE="+f.profile, "MCE4D_WIN_LARGE_CRASH_POINT="+point,
				"MCE4D_WIN_LARGE_CRASH_REVISION="+revision, "MCE4D_WIN_LARGE_CRASH_EXPECT="+checkpoint)
			raw, err := cmd.CombinedOutput()
			if point != "" {
				var code *exec.ExitError
				if !errors.As(err, &code) || code.ExitCode() != 79 {
					t.Fatalf("did not stop at %s: %v %s", point, err, raw)
				}
				return sqlite.WindowsRevisionPublication{}
			}
			var publication sqlite.WindowsRevisionPublication
			if err != nil || json.Unmarshal(bytes.SplitN(raw, []byte("\n"), 2)[0], &publication) != nil {
				t.Fatalf("could not reconcile %s: %v %s", revision, err, raw)
			}
			return publication
		}
		read := func(rev string) string {
			t.Helper()
			body := []byte("revision " + rev + "\n")
			var generation string
			_, err := sqlite.ReadWindowsPublishedRevision(ctx, f.root, f.worktree, f.profile, func(p sqlite.WindowsRevisionPublication, stage *index.RevisionStage) error {
				generation = p.Generation
				if p.Revision != rev {
					return fmt.Errorf("wrong visible revision: %s", p.Revision)
				}
				raw, err := stage.ReadSourceRange(ctx, index.RevisionSourceRangeRequest{
					Path: "source.dart", FileSHA256: fmt.Sprintf("%x", sha256.Sum256(body)), End: int64(len(body)),
				})
				if err != nil || !bytes.Equal(raw.Data, body) {
					return fmt.Errorf("published source mismatch: %w", err)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			return generation
		}
		active := strings.Repeat("a", 40)
		baseline := child(active, "", "open")
		if read(active) != baseline.Generation {
			t.Fatal("baseline publication mismatch")
		}
		for i, point := range []string{"before-batch", "after-batch", "prepared-file", "published-name"} {
			t.Run(point, func(t *testing.T) {
				revision := strings.Repeat(fmt.Sprint(i+1), 40)
				child(revision, point, "open")
				if point == "published-name" {
					active = revision
				}
				visible := read(active)
				checkpoint := "sealed"
				if point == "before-batch" {
					checkpoint = "open"
				} else if point == "after-batch" {
					checkpoint = "committed"
				}
				resumed := child(revision, "", checkpoint)
				if resumed.Revision != revision || read(revision) != resumed.Generation ||
					resumed.Reused != (point == "published-name") ||
					(resumed.Generation == visible) != (point == "published-name") {
					t.Fatalf("unexpected reconciliation at %s: %+v, previous generation %s", point, resumed, visible)
				}
				active = revision
			})
		}
	})
}

type revisionFixtureSource struct {
	path string
	body []byte
}

func revisionFixtureBuilder(ctx context.Context, rows []revisionFixtureSource) func(sqlite.WindowsRevisionBuildScope) (index.RevisionManifest, error) {
	return func(scope sqlite.WindowsRevisionBuildScope) (index.RevisionManifest, error) {
		digest := sha256.New()
		enc := json.NewEncoder(digest)
		if err := enc.Encode([]any{1, scope.Digest}); err != nil {
			return index.RevisionManifest{}, err
		}
		var total int64
		for i, row := range rows {
			n := int64(i + 1)
			hash := fmt.Sprintf("%x", sha256.Sum256(row.body))
			batch := index.RevisionStageBatch{Number: n, Complete: i == len(rows)-1, Parts: []index.RevisionStagePart{
				{Entry: n, Path: row.path, FileSize: int64(len(row.body)), FileSHA256: hash, Data: row.body},
			}}
			if err := scope.Stage.CommitBatch(ctx, batch); err != nil {
				return index.RevisionManifest{}, err
			}
			if err := enc.Encode([]any{n, row.path, len(row.body), hash, ""}); err != nil {
				return index.RevisionManifest{}, err
			}
			total += int64(len(row.body))
		}
		return index.RevisionManifest{Digest: fmt.Sprintf("%x", digest.Sum(nil)), Entries: int64(len(rows)),
			SourceFiles: int64(len(rows)), SourceBytes: total}, nil
	}
}

func TestLargeResumeRechecksPolicy(t *testing.T) {
	testWindowsPackagedProfile(t, func(ctx context.Context, f windowsRevisionFixture) {
		req := sqlite.WindowsRevisionRequest{Installation: f.root, Worktree: f.worktree, Profile: f.profile,
			Revision: strings.Repeat("a", 40), MaxDatabaseBytes: 32 << 20}
		src := revisionFixtureSource{path: "source.dart", body: []byte("small source\n")}
		build := revisionFixtureBuilder(ctx, []revisionFixtureSource{src})
		baseline, err := sqlite.RunWindowsRevisionPublication(ctx, req, build)
		if err != nil {
			t.Fatal(err)
		}
		expect := index.RevisionSourceRangeRequest{Path: src.path, End: int64(len(src.body)),
			FileSHA256: fmt.Sprintf("%x", sha256.Sum256(src.body))}
		verify := func(stage *index.RevisionStage) error {
			got, err := stage.ReadSourceRange(ctx, expect)
			if err != nil || !bytes.Equal(got.Data, src.body) {
				return fmt.Errorf("active source missing: %w", err)
			}
			return nil
		}
		next := req
		next.Revision = strings.Repeat("b", 40)
		big := revisionFixtureSource{path: src.path, body: bytes.Repeat([]byte("big fixture line\n"), 35000)}
		next.MaxDatabaseBytes = 128 << 10
		started := false
		if _, err := sqlite.RunWindowsRevisionPublication(ctx, next, func(scope sqlite.WindowsRevisionBuildScope) (index.RevisionManifest, error) {
			started = true
			return revisionFixtureBuilder(ctx, []revisionFixtureSource{big})(scope)
		}); !started || !errors.Is(err, sqlite.ErrStateLimit) {
			t.Fatalf("missing effective SQLite disk quota failure: started=%v, %v", started, err)
		}

		second := req
		second.Worktree, second.Profile = f.second, f.secondProfile
		next.MaxDatabaseBytes = req.MaxDatabaseBytes
		_, err = sqlite.ReadWindowsPublishedRevision(ctx, f.root, f.worktree, f.profile, func(p sqlite.WindowsRevisionPublication, pinned *index.RevisionStage) error {
			if p.Generation != baseline.Generation {
				return fmt.Errorf("quota failure replaced active generation: %s", p.Generation)
			}
			if err := verify(pinned); err != nil {
				return err
			}
			_, err := sqlite.RunWindowsRevisionPublication(ctx, next, func(scope sqlite.WindowsRevisionBuildScope) (index.RevisionManifest, error) {
				checkpoint, err := scope.Stage.Checkpoint(ctx)
				if err != nil || checkpoint.Batches != 0 {
					return index.RevisionManifest{}, fmt.Errorf("failed quota batch committed: %+v, %w", checkpoint, err)
				}
				if _, err := sqlite.RunWindowsRevisionPublication(ctx, req, build); !errors.Is(err, runtime.ErrWorktreeBusy) {
					return index.RevisionManifest{}, fmt.Errorf("same worktree admitted a second writer: %w", err)
				}
				if _, err := sqlite.RunWindowsRevisionPublication(ctx, second, build); err != nil {
					return index.RevisionManifest{}, fmt.Errorf("independent worktree refused write: %w", err)
				}
				return build(scope)
			})
			if err != nil {
				return err
			}
			return verify(pinned)
		})
		if err != nil {
			t.Fatal(err)
		}
		var oldDigest string
		stopped := errors.New("fixture stops after staging")
		blocked := req
		blocked.Revision = strings.Repeat("c", 40)
		if _, err := sqlite.RunWindowsRevisionPublication(ctx, blocked, func(scope sqlite.WindowsRevisionBuildScope) (index.RevisionManifest, error) {
			oldDigest = scope.Digest
			manifest, err := build(scope)
			return manifest, errors.Join(err, stopped)
		}); !errors.Is(err, stopped) {
			t.Fatalf("staging stop: %v", err)
		}
		limits := model.DefaultRuntimeConfig().Core
		changed := model.PolicyAdminRequest{WorktreeID: f.worktree, ExpectedEpoch: 1, Policy: model.PolicyConfig{
			SchemaVersion: 1, AllowedRoots: []string{f.target}, DeniedGlobs: []string{src.path},
			DependencyRoots: []string{}, AllowedExecutables: []model.AllowedExecutable{}, TrustedRulePaths: []string{},
			MaxFileBytes: limits.MaxFileBytes, MaxSourceBytes: limits.MaxSourceBytesPerSnapshot, MaxOutputBytes: limits.MaxOutputBytes,
			SecretRulesVersion: "builtin-v1",
		}}
		raw, err := json.Marshal(changed)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := sqlite.SetWindowsCatalogPolicy(ctx, f.root, f.worktree, raw); err != nil {
			t.Fatal(err)
		}
		wasRead := false
		_, err = sqlite.ReadWindowsPublishedRevision(ctx, f.root, f.worktree, f.profile, func(_ sqlite.WindowsRevisionPublication, _ *index.RevisionStage) error {
			wasRead = true
			return nil
		})
		if wasRead || !errors.Is(err, sqlite.ErrProfileDenied) {
			t.Fatalf("revoked generation served: %v, read=%v", err, wasRead)
		}
		denied := false
		_, err = sqlite.RunWindowsRevisionPublication(ctx, blocked, func(scope sqlite.WindowsRevisionBuildScope) (index.RevisionManifest, error) {
			state, err := scope.Stage.Checkpoint(ctx)
			if err != nil || state.Batches != 0 || scope.Digest == oldDigest {
				return index.RevisionManifest{}, fmt.Errorf("new policy reused stale draft: %+v, %w", state, err)
			}
			denied = true
			return build(scope)
		})
		if !denied || !errors.Is(err, policy.ErrDeniedPath) {
			t.Fatalf("changed policy admitted blocked path: %v", err)
		}
		if _, err := sqlite.ReadWindowsPublishedRevision(ctx, f.root, f.second, f.secondProfile, func(_ sqlite.WindowsRevisionPublication, stage *index.RevisionStage) error {
			return verify(stage)
		}); err != nil {
			t.Fatalf("first worktree policy invalidated the other scope: %v", err)
		}
		t.Log("SQLITE_FULL quota preserved old head; resume worked with a larger budget; one writer per worktree; pinned reader and separate worktree preserved; changed policy denied old head and draft")
	})
}

func TestLargeReadStaysWithinPageBudget(t *testing.T) {
	testWindowsPackagedProfile(t, func(ctx context.Context, f windowsRevisionFixture) {
		target := revisionFixtureSource{path: "source.dart", body: bytes.Repeat([]byte("package example\n"), 32768)}
		unrelated := bytes.Repeat([]byte("unrelated fixture text\n"), 8192)
		hash := fmt.Sprintf("%x", sha256.Sum256(target.body))
		for _, count := range []int{2, 96} {
			rev := strings.Repeat("d", 40)
			if count > 2 {
				rev = strings.Repeat("e", 40)
			}
			req := sqlite.WindowsRevisionRequest{Installation: f.root, Worktree: f.worktree, Profile: f.profile, Revision: rev, MaxDatabaseBytes: 96 << 20}
			sources := []revisionFixtureSource{target}
			for i := 1; i < count; i++ {
				sources = append(sources, revisionFixtureSource{fmt.Sprintf("unrelated/%03d.dart", i), unrelated})
			}
			if _, err := sqlite.RunWindowsRevisionPublication(ctx, req, revisionFixtureBuilder(ctx, sources)); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(ctx, filepath.Join(f.bin, "journal.test.exe"), "-test.run=^TestWindowsLargeRevisionReadWorker$")
			cmd.Env = append(os.Environ(), "MCE4D_WIN_LARGE_READ_ROOT="+f.root, "MCE4D_WIN_LARGE_READ_WORKTREE="+f.worktree,
				"MCE4D_WIN_LARGE_READ_PROFILE="+f.profile, "MCE4D_WIN_LARGE_READ_REVISION="+rev, "MCE4D_WIN_LARGE_READ_HASH="+hash)
			raw, err := cmd.CombinedOutput()
			var observed struct {
				sqlite.WindowsRevisionReadVolume
				PeakRSS uint64
			}
			if err != nil || json.Unmarshal(bytes.SplitN(raw, []byte("\n"), 2)[0], &observed) != nil {
				t.Fatalf("native reader did not report: %v %s", err, raw)
			}
			base := filepath.Join(f.root, "control", "worktrees", f.worktree, "revision-"+f.profile)
			record, err := os.ReadFile(filepath.Join(base, "revision-head.json"))
			if err != nil {
				t.Fatal(err)
			}
			var active struct{ Binding string }
			if err := json.Unmarshal(record, &active); err != nil || !model.ValidDigest(active.Binding) {
				t.Fatalf("invalid owner head: %v", err)
			}
			path := filepath.Join(base, "job-"+active.Binding, "data", "revision.sqlite")
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("revision entries=%d db_bytes=%d read_bytes=%d proof_bytes=%d reader_peak_rss=%d", count, info.Size(), observed.DatabaseBytes, observed.ProofBytes, observed.PeakRSS)
			if observed.DatabaseBytes <= 0 || observed.DatabaseBytes > 2<<20 || observed.ProofBytes <= 0 || observed.ProofBytes > 256<<10 ||
				observed.PeakRSS == 0 || observed.PeakRSS > 192<<20 || count > 2 && observed.DatabaseBytes > info.Size()/4 {
				t.Fatalf("reader exceeded budget: %+v", observed)
			}
			if count == 2 {
				continue
			}
			_, err = sqlite.ReadWindowsPublishedRevision(ctx, f.root, f.worktree, f.profile, func(_ sqlite.WindowsRevisionPublication, _ *index.RevisionStage) error {
				if writer, err := os.OpenFile(path, os.O_WRONLY, 0); err == nil {
					_ = writer.Close()
					return errors.New("sealed database admitted a second writer")
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			writer, err := os.OpenFile(path, os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := writer.WriteAt([]byte{0}, 0); err != nil {
				_ = writer.Close()
				t.Fatal(err)
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			opened := false
			_, err = sqlite.ReadWindowsPublishedRevision(ctx, f.root, f.worktree, f.profile, func(_ sqlite.WindowsRevisionPublication, _ *index.RevisionStage) error {
				opened = true
				return nil
			})
			if opened || !errors.Is(err, sqlite.ErrStoreRecoveryRequired) {
				t.Fatalf("corrupted sealed SQLite page reached reader: opened=%v err=%v", opened, err)
			}
		}
	})
}

func TestLargeRevisionRestoreAndCollect(t *testing.T) {
	testWindowsPackagedProfile(t, func(ctx context.Context, f windowsRevisionFixture) {
		req := sqlite.WindowsRevisionRequest{Installation: f.root, Worktree: f.worktree, Profile: f.profile,
			Revision: strings.Repeat("f", 40), MaxDatabaseBytes: 20 << 20}
		sources := []revisionFixtureSource{{"source.dart", []byte("package fixture\n")}}
		var oldBinding string
		old, err := sqlite.RunWindowsRevisionPublication(ctx, req, func(scope sqlite.WindowsRevisionBuildScope) (index.RevisionManifest, error) {
			oldBinding = scope.Digest
			return revisionFixtureBuilder(ctx, sources)(scope)
		})
		if err != nil {
			t.Fatal(err)
		}
		base := filepath.Join(f.root, "control", "worktrees", f.worktree)
		target := filepath.Join(base, "backups", "large-revision-rollback")
		backup, err := sqlite.BackupWindowsProtectedStore(ctx, f.root, "worktree", f.worktree, target)
		if err != nil || backup.FileCount != 3 {
			t.Fatalf("legacy backup should contain index, records and manifest: %+v, %v", backup, err)
		}
		if collect, err := sqlite.CollectWindowsSupersededRevision(ctx, f.root, f.worktree, f.profile, oldBinding, false); err != nil || collect.Eligible {
			t.Fatalf("live revision was collectible: %+v, %v", collect, err)
		}
		restored, err := sqlite.RestoreWindowsProtectedStore(ctx, f.root, filepath.Join(target, "backup.json"), true, 5*time.Second)
		if err != nil || restored.Outcome != "restored" {
			t.Fatalf("legacy rollback: %+v, %v", restored, err)
		}
		read := func() (active string, err error) {
			_, err = sqlite.ReadWindowsPublishedRevision(ctx, f.root, f.worktree, f.profile, func(p sqlite.WindowsRevisionPublication, _ *index.RevisionStage) error {
				active = p.Generation
				return nil
			})
			return active, err
		}
		if active, err := read(); active != "" || !errors.Is(err, sqlite.ErrProfileDenied) {
			t.Fatalf("restore left a large revision active: %s, %v", active, err)
		}
		next, err := sqlite.RunWindowsRevisionPublication(ctx, req, revisionFixtureBuilder(ctx, sources))
		if err != nil || next.Generation == old.Generation || next.Reused {
			t.Fatalf("reindex after restore: %+v, %v", next, err)
		}
		plan, err := sqlite.CollectWindowsSupersededRevision(ctx, f.root, f.worktree, f.profile, oldBinding, false)
		if err != nil || !plan.Eligible || plan.Removed {
			t.Fatalf("GC report-only: %+v, %v", plan, err)
		}
		gcCLI := func(expected int, flags ...string) sqlite.WindowsRevisionCollection {
			t.Helper()
			args := append([]string{"store", "gc", "--worktree-id", f.worktree, "--profile-id", f.profile,
				"--revision-job", oldBinding}, flags...)
			cmd := exec.CommandContext(ctx, filepath.Join(f.bin, "mce4d.exe"), args...)
			cmd.Env = append(os.Environ(), "MCE4D_HOME="+f.root, "MCE4D_WINDOWS_ROLE_IPC=1")
			raw, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			var outcome sqlite.WindowsRevisionCollection
			if expected != 0 && errors.As(err, &exit) && exit.ExitCode() == expected {
				return outcome
			}
			if expected != 0 || err != nil || json.Unmarshal(raw, &outcome) != nil {
				t.Fatalf("GC CLI expected exit %d: %v %s", expected, err, raw)
			}
			return outcome
		}
		if reported := gcCLI(0, "--report-only"); reported != plan {
			t.Fatalf("GC CLI report disagreed with owner: %+v", reported)
		}
		gcCLI(2, "--apply")
		jobDir := filepath.Join(base, "revision-"+f.profile, "job-"+oldBinding)
		if _, err := os.Stat(filepath.Join(jobDir, "data", "revision.sqlite")); err != nil {
			t.Fatalf("GC report-only changed old generation: %v", err)
		}
		removed := gcCLI(0, "--apply", "--confirm")
		if !removed.Eligible || !removed.Removed {
			t.Fatalf("GC apply: %+v", removed)
		}
		if _, err := os.Stat(jobDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("superseded directory survived: %v", err)
		}
		repeated, err := sqlite.CollectWindowsSupersededRevision(ctx, f.root, f.worktree, f.profile, oldBinding, true)
		if err != nil || repeated != removed {
			t.Fatalf("GC retry lost previous outcome: %+v, %v", repeated, err)
		}
		if active, err := read(); active != next.Generation || err != nil {
			t.Fatalf("reclaim changed active revision: %s, %v", active, err)
		}
		t.Log("legacy backup and restore rotated incarnation, denied old revision, rebuilt the same commit, and collected only the superseded job")
	})
}

// The checked-out clone is a test source. Git identity and SHA-256 come from
// the independently captured commit oracle, without granting a CLI transport.
func TestLargeVittradeCopyPublishesThroughWindowsOwner(t *testing.T) {
	scopePath, copyPath, oraclePath := os.Getenv("MCE4D_XL00_VITTRADE_SCOPE"), os.Getenv("MCE4D_XL01_COPY"), os.Getenv("MCE4D_XL01_ORACLE")
	if scopePath == "" || copyPath == "" || oraclePath == "" {
		t.Skip("requires the previously registered isolated Vittrade copy and its Git oracle")
	}
	trial := filepath.Dir(scopePath)
	if !filepath.IsAbs(trial) || !strings.HasPrefix(filepath.Base(trial), "20261125-xl00-") ||
		copyPath != filepath.Join(trial, "repo") || oraclePath != filepath.Join(trial, "source-oracle.ndjson") {
		t.Fatal("owner fixture paths do not match the isolated XL00 directory")
	}
	raw, err := os.ReadFile(scopePath)
	if err != nil {
		t.Fatal(err)
	}
	var env struct{ Home, Worktree, Profile string }
	if err := json.Unmarshal(raw, &env); err != nil || env.Home != filepath.Join(trial, "protected", "profile") {
		t.Fatalf("unexpected protected Vittrade fixture: %v", err)
	}
	t.Setenv("MCE4D_WINDOWS_ROLE_IPC", "1")
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	proof, err := os.OpenFile(filepath.Join(t.TempDir(), "chunks.sha256"), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer proof.Close()
	revision := "1814ac67548595121026d86cb02d2d61cdb005af"
	request := sqlite.WindowsRevisionRequest{Installation: env.Home, Worktree: env.Worktree, Profile: env.Profile, Revision: revision, MaxDatabaseBytes: 512 << 20}
	var dart, binary, blocked int64
	publication, err := sqlite.RunWindowsRevisionPublication(ctx, request, func(scope sqlite.WindowsRevisionBuildScope) (expected index.RevisionManifest, buildErr error) {
		root, err := scope.Target.CanonicalPath()
		if err != nil || !strings.EqualFold(root, copyPath) {
			return expected, fmt.Errorf("owner opened a different registered root: %w", err)
		}
		input, err := os.Open(oraclePath)
		if err != nil {
			return expected, err
		}
		defer input.Close()
		limit := int(scope.Binding.Policy.MaxFileBytes)
		scanner, err := policy.NewScanner(limit)
		if err != nil {
			return expected, err
		}
		hash := sha256.New()
		enc := json.NewEncoder(hash)
		if err := enc.Encode([]any{1, scope.Digest}); err != nil {
			return expected, err
		}
		batch := index.RevisionStageBatch{Number: 1}
		buffered := 0
		flush := func(done bool) error {
			batch.Complete = done
			if err := scope.Stage.CommitBatch(ctx, batch); err != nil {
				return err
			}
			batch = index.RevisionStageBatch{Number: batch.Number + 1}
			buffered = 0
			return nil
		}
		add := func(part index.RevisionStagePart) error {
			if len(batch.Parts) >= 96 || buffered+len(part.Data) > 4<<20 {
				if err := flush(false); err != nil {
					return err
				}
			}
			buffered += len(part.Data)
			batch.Parts = append(batch.Parts, part)
			return nil
		}
		entries := bufio.NewScanner(input)
		for entries.Scan() {
			var record struct {
				Path, Mode, OID, SHA256 string
				Size                    int64 `json:"bytes"`
			}
			if err := json.Unmarshal(entries.Bytes(), &record); err != nil {
				return expected, err
			}
			expected.Entries++
			entry := inventory.RevisionTreeEntry{Sequence: expected.Entries, Path: record.Path, ObjectID: record.OID, Mode: record.Mode, Size: record.Size}
			item := index.RevisionStagePart{Entry: entry.Sequence, Path: entry.Path, FileSize: entry.Size}
			var returned int64
			streamErr := inventory.StreamRevisionBlob(ctx, entry, limit, scanner, scope.Check, func(_ context.Context, oid string) (io.ReadCloser, error) {
				if oid != entry.ObjectID {
					return nil, inventory.ErrRevisionBlobChanged
				}
				return scope.Target.OpenImmutableRegular(entry.Path)
			}, proof, func(file string, offset int64, body []byte) error {
				if file != record.SHA256 || offset != returned {
					return inventory.ErrRevisionBlobChanged
				}
				chunk := item
				chunk.FileSHA256, chunk.Offset, chunk.Data = file, offset, bytes.Clone(body)
				returned += int64(len(body))
				return add(chunk)
			})
			switch {
			case errors.Is(streamErr, policy.ErrSecretBlocked):
				blocked++
				item.Exclusion = "content_policy"
			case errors.Is(streamErr, policy.ErrInvalidText):
				binary++
				item.Exclusion = "binary"
			case streamErr != nil:
				return expected, fmt.Errorf("entry %d: %w", entry.Sequence, streamErr)
			default:
				if returned != record.Size {
					return expected, inventory.ErrRevisionBlobChanged
				}
				item.FileSHA256 = record.SHA256
				expected.SourceFiles++
				expected.SourceBytes += returned
				if strings.HasSuffix(record.Path, ".dart") {
					dart++
				}
			}
			if item.Exclusion != "" {
				if returned != 0 {
					return expected, fmt.Errorf("denied source reached stage")
				}
				if err := add(item); err != nil {
					return expected, err
				}
			}
			if err := enc.Encode([]any{item.Entry, item.Path, item.FileSize, item.FileSHA256, item.Exclusion}); err != nil {
				return expected, err
			}
		}
		if err := entries.Err(); err != nil {
			return expected, err
		}
		if err := flush(true); err != nil {
			return expected, err
		}
		expected.Digest = fmt.Sprintf("%x", hash.Sum(nil))
		return expected, nil
	})
	if err != nil || publication.Manifest.Entries != 4182 || publication.Manifest.SourceFiles != 4093 || publication.Manifest.SourceBytes != 36497998 {
		t.Fatalf("published Vittrade coverage: %+v, %v", publication, err)
	}
	if !publication.Reused && (dart != 3618 || binary != 83 || blocked != 6) {
		t.Fatalf("unexpected Vittrade source classification: dart=%d binary=%d blocked=%d", dart, binary, blocked)
	}
	var fetched bool
	volume, err := sqlite.ReadWindowsPublishedRevision(ctx, env.Home, env.Worktree, env.Profile, func(got sqlite.WindowsRevisionPublication, stage *index.RevisionStage) error {
		if got.Generation != publication.Generation || got.Revision != revision || got.Manifest != publication.Manifest {
			return errors.New("published generation did not match owner receipt")
		}
		offset, err := stage.FindTextInFile(ctx, "flutter_app/lib/main.dart", "void main() {")
		fetched = offset == 607 && err == nil
		return err
	})
	if err != nil || !fetched {
		t.Fatalf("published Vittrade source oracle: fetched=%v, %v", fetched, err)
	}
	if !publication.Reused {
		t.Logf("Vittrade build classification: Dart=%d binary=%d blocked=%d", dart, binary, blocked)
	}
	t.Logf("Vittrade copy: revision=%s generation=%s reused=%t entries=%d accepted=%d source_bytes=%d sample_offset=607 DB_read=%d proof_read=%d manifest=%s",
		revision, publication.Generation, publication.Reused, publication.Manifest.Entries, publication.Manifest.SourceFiles,
		publication.Manifest.SourceBytes, volume.DatabaseBytes, volume.ProofBytes, publication.Manifest.Digest)
}

func TestLargeQueryUsesPublishedRevision(t *testing.T) {
	copyPath, gitPath := os.Getenv("MCE4D_XL04_CLI_COPY"), os.Getenv("MCE4D_XL04_GIT")
	if copyPath == "" || gitPath == "" {
		t.Skip("requires the isolated XL00 copy and installed Git for Windows")
	}
	if !filepath.IsAbs(copyPath) || filepath.Base(copyPath) != "repo" ||
		!strings.HasPrefix(filepath.Base(filepath.Dir(copyPath)), "20261125-xl00-") {
		t.Fatal("fixture is not the isolated XL00 Vittrade copy")
	}
	testWindowsPackagedProfile(t, func(ctx context.Context, f windowsRevisionFixture) {
		const revision = "1814ac67548595121026d86cb02d2d61cdb005af"
		call := func(oid string, code int) []byte {
			t.Helper()
			command := exec.CommandContext(ctx, filepath.Join(f.bin, "mce4d.exe"), "index", "--worktree-id", f.copies[0].worktree,
				"--profile-id", f.copies[0].profile, "--revision", oid)
			command.Env = append(os.Environ(), "MCE4D_HOME="+f.root, "MCE4D_WINDOWS_ROLE_IPC=1")
			output, err := command.CombinedOutput()
			got := 0
			if err != nil {
				var exited *exec.ExitError
				if !errors.As(err, &exited) {
					t.Fatal(err)
				}
				got = exited.ExitCode()
			}
			if got != code {
				detail := compose.RunWindowsRevisionIndex(ctx, f.root, "", f.copies[0].worktree, f.copies[0].profile, oid, 4, func(compose.NativeRevisionProgress) error { return nil })
				t.Logf("native boundary detail: %v", detail)
				t.Fatalf("revision CLI returned %d, expected %d: %s", got, code, output)
			}
			return output
		}
		call(revision, 3)
		git, err := os.Open(gitPath)
		if err != nil {
			t.Fatal(err)
		}
		hash := sha256.New()
		if _, err := io.Copy(hash, git); err != nil {
			_ = git.Close()
			t.Fatal(err)
		}
		if err := git.Close(); err != nil {
			t.Fatal(err)
		}
		defaults := model.DefaultRuntimeConfig().Core
		policy := model.PolicyAdminRequest{WorktreeID: f.copies[0].worktree, ExpectedEpoch: 1, Policy: model.PolicyConfig{
			SchemaVersion: 1, AllowedRoots: []string{copyPath}, DeniedGlobs: []string{}, TrustedRulePaths: []string{}, DependencyRoots: []string{},
			AllowedExecutables: []model.AllowedExecutable{{Path: gitPath, SHA256: fmt.Sprintf("%x", hash.Sum(nil))}},
			MaxFileBytes:       defaults.MaxFileBytes, MaxSourceBytes: defaults.MaxSourceBytesPerSnapshot,
			MaxOutputBytes: defaults.MaxOutputBytes, SecretRulesVersion: "builtin-v1",
		}}
		payload, err := json.Marshal(policy)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := sqlite.SetWindowsCatalogPolicy(ctx, f.root, f.copies[0].worktree, payload); err != nil {
			t.Fatal(err)
		}
		call(strings.Repeat("1", 40), 3)
		output := call(revision, 0)
		if !bytes.Contains(output, []byte("phase=published enumerated=4182 indexed=4093 bytes=36497998 inventory_remaining=0")) ||
			!bytes.Contains(output, []byte("inventory_remaining=unknown")) {
			t.Fatalf("missing staged or final progress: %s", output)
		}
		reused := call(revision, 0)
		if bytes.Contains(reused, []byte("phase=staging")) || !bytes.Contains(reused, []byte("phase=published")) {
			t.Fatalf("published revision was rebuilt: %s", reused)
		}
		query := func(operation, body string) model.Response {
			t.Helper()
			cli := exec.CommandContext(ctx, filepath.Join(f.bin, "mce4d.exe"), "--worktree-id", f.copies[0].worktree, "--profile-id", f.copies[0].profile, "query", operation, "--input-json", "-")
			cli.Env = append(os.Environ(), "MCE4D_HOME="+f.root, "MCE4D_WINDOWS_ROLE_IPC=1")
			cli.Stdin = strings.NewReader(body)
			stdout, err := cli.Output()
			var exited *exec.ExitError
			if err != nil && (!errors.As(err, &exited) || exited.ExitCode() != 6) {
				t.Fatalf("query %s: %v %s", operation, err, stdout)
			}
			status, decodeErr := model.DecodeResponseJSON(stdout, 131072, 4, operation, false)
			if decodeErr != nil {
				t.Fatalf("query %s: %v %s", operation, err, stdout)
			}
			return status
		}
		status := query("status", "{}")
		details, ok := status.Data.(model.StatusData)
		if !ok || details.IndexState != "published" || !strings.Contains(status.Coverage.ScopeDescription, revision) {
			t.Fatalf("normal CLI status did not show the published revision: %+v", status)
		}
		generation := details.Scopes[0].GenerationID
		probe := map[string]any{"mode": "text", "query": "void main() {", "limit": 1}
		var source model.SourceRef
		var requestAtMatch map[string]any
		for page := 0; page < 40 && source.Path == ""; page++ {
			raw, _ := json.Marshal(probe)
			response := query("locate", string(raw))
			data, ok := response.Data.(model.LocateData)
			if !ok {
				t.Fatalf("missing locate data: %+v", response)
			}
			for _, candidate := range data.Candidates {
				for _, ref := range candidate.SourceRefs {
					if ref.Path == "flutter_app/lib/main.dart" && ref.Range.StartByte == 607 {
						source = ref
						requestAtMatch = map[string]any{}
						for k, v := range probe {
							requestAtMatch[k] = v
						}
					}
				}
			}
			if response.Pagination.NextCursor == nil {
				break
			}
			probe["cursor"] = *response.Pagination.NextCursor
		}
		if source.GenerationID != generation || source.Range.EndByte != 620 {
			t.Fatalf("CLI did not return the pinned sample range: %+v", source)
		}
		verifyPackagedRevisionReaders(t, ctx, f, revision, source, requestAtMatch, "void main() {")
		volume, err := sqlite.ReadWindowsPublishedRevision(ctx, f.root, f.copies[0].worktree, f.copies[0].profile, func(p sqlite.WindowsRevisionPublication, stage *index.RevisionStage) error {
			if p.Revision != revision || p.Manifest.SourceFiles != 4093 || p.Manifest.Entries != 4182 ||
				!bytes.Contains(output, []byte(p.Generation)) || !bytes.Contains(reused, []byte(p.Generation)) {
				return fmt.Errorf("publisher changed generation or coverage: %+v", p)
			}
			offset, err := stage.FindTextInFile(ctx, "flutter_app/lib/main.dart", "void main() {")
			if err != nil || offset != 607 {
				return fmt.Errorf("source offset=%d: %w", offset, err)
			}
			comparePublishedVittradeInventory(t, ctx, stage, filepath.Join(filepath.Dir(copyPath), "source-oracle.ndjson"))
			t.Logf("CLI published native Git revision %s generation %s with digest %s; 4182 entries, 4093 sources, 36497998 bytes; reused, offset=%d", revision, p.Generation, p.Manifest.Digest, offset)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("verified SQLite bytes=%d proof bytes=%d", volume.DatabaseBytes, volume.ProofBytes)
		parentCmd := exec.CommandContext(ctx, gitPath, "--no-lazy-fetch", "--no-optional-locks", "-C", copyPath, "rev-parse", "--verify", revision+"^")
		parentBytes, err := parentCmd.Output()
		parent := strings.TrimSpace(string(parentBytes))
		if err != nil || len(parent) != 40 || parent == revision {
			t.Fatalf("missing previous Git fixture commit: %v", err)
		}
		call(parent, 0)
		stale, _ := json.Marshal(requestAtMatch)
		if _, ok := requestAtMatch["cursor"]; !ok {
			t.Fatal("fixture should exercise a continuation")
		}
		queryOld := exec.CommandContext(ctx, filepath.Join(f.bin, "mce4d.exe"), "--worktree-id", f.copies[0].worktree, "--profile-id", f.copies[0].profile,
			"query", "locate", "--input-json", "-")
		queryOld.Env = append(os.Environ(), "MCE4D_HOME="+f.root, "MCE4D_WINDOWS_ROLE_IPC=1")
		queryOld.Stdin = bytes.NewReader(stale)
		staleOutput, err := queryOld.Output()
		if err == nil || !bytes.Contains(staleOutput, []byte("CURSOR_EXPIRED")) {
			t.Fatalf("old cursor survived a revision switch: %s, %v", staleOutput, err)
		}
		t.Log("Old CLI/MCP cursor expired after publishing the parent commit from the same isolated Git copy.")

	}, copyPath)
}

func verifyPackagedRevisionReaders(t *testing.T, ctx context.Context, f windowsRevisionFixture, revision string, source model.SourceRef, body map[string]any, expected string) {
	t.Helper()
	cmd := exec.CommandContext(ctx, filepath.Join(f.bin, "mce4d.exe"), "mcp", "--worktree-id", f.copies[0].worktree, "--profile-id", f.copies[0].profile)
	cmd.Env = append(os.Environ(), "MCE4D_HOME="+f.root, "MCE4D_WINDOWS_ROLE_IPC=1")
	client := sdk.NewClient(&sdk.Implementation{Name: "mce4d_revision_fixture", Version: "1"}, nil)
	session, err := client.Connect(ctx, &sdk.CommandTransport{Command: cmd, TerminateDuration: 3 * time.Second}, nil)
	if err != nil {
		t.Fatal(err)
	}
	result, err := session.CallTool(ctx, &sdk.CallToolParams{Name: "mce4d_locate", Arguments: body})
	closeErr := session.Close()
	if err != nil || closeErr != nil || result == nil || result.IsError || len(result.Content) != 1 {
		t.Fatalf("MCP locate failed: %v, %v, %+v", err, closeErr, result)
	}
	message, ok := result.Content[0].(*sdk.TextContent)
	if !ok {
		t.Fatal("MCP did not return its standard text block")
	}
	decoded, err := model.DecodeResponseJSON([]byte(message.Text), 131072, 4, "locate", false)
	if err != nil {
		t.Fatal(err)
	}
	data, ok := decoded.Data.(model.LocateData)
	if !ok || len(data.Candidates) != 1 || len(data.Candidates[0].SourceRefs) != 1 || data.Candidates[0].SourceRefs[0] != source {
		t.Fatalf("MCP changed the CLI source range: %+v", decoded)
	}
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	u, code := startPackagedWindowsExplorer(t, child, f.bin, f.root, f.copies[0].worktree, f.copies[0].profile)
	origin := u.Scheme + "://" + u.Host
	httpClient := &http.Client{Timeout: 15 * time.Second}
	var bearer string
	request := func(verb, endpoint string, body any, want int) []byte {
		t.Helper()
		var payload io.Reader
		if body != nil {
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			payload = bytes.NewReader(raw)
		}
		req, err := http.NewRequestWithContext(ctx, verb, origin+"/api/explorer/v1"+endpoint, payload)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", origin)
		req.Header.Set("X-MCE4D-Intent", "explorer")
		req.Header.Set("Content-Type", "application/json")
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 131072))
		if err != nil || resp.StatusCode != want {
			t.Fatalf("Explorer %s got %d, want %d: %s", endpoint, resp.StatusCode, want, raw)
		}
		return raw
	}
	var sessionInfo struct {
		Data model.BootstrapData `json:"data"`
	}
	if err := json.Unmarshal(request("POST", "/session/bootstrap", map[string]string{"code": code}, 200), &sessionInfo); err != nil || sessionInfo.Data.Bearer == "" {
		t.Fatalf("Explorer bootstrap: %v", err)
	}
	bearer = sessionInfo.Data.Bearer
	workspace := request("GET", "/workspace", nil, 200)
	if !bytes.Contains(workspace, []byte(revision)) || !bytes.Contains(workspace, []byte(source.GenerationID)) {
		t.Fatalf("Explorer did not pin the CLI revision")
	}
	raw := request("POST", "/source/read", model.SourceReadRequest{SourceRef: source}, 200)
	var resultInfo struct {
		Data model.SourceData `json:"data"`
	}
	if err := json.Unmarshal(raw, &resultInfo); err != nil || resultInfo.Data.Content != expected || resultInfo.Data.SourceRef != source {
		t.Fatalf("Explorer exact byte read differed: %+v, %v", resultInfo.Data, err)
	}
	oversized := source
	oversized.Range.EndByte = oversized.Range.StartByte + 8192
	outputCap := int64(4096)
	if raw := request("POST", "/source/read", model.SourceReadRequest{SourceRef: oversized, MaxOutputBytes: &outputCap}, 413); !bytes.Contains(raw, []byte("RESULT_TOO_LARGE")) {
		t.Fatal("Explorer did not expose the source budget failure")
	}
	graph := request("POST", "/graph/query", map[string]any{"root": map[string]string{"kind": "workspace"}}, 200)
	if !bytes.Contains(graph, []byte("SEMANTIC_INDEX_UNAVAILABLE")) {
		t.Fatal("Explorer graph omitted the semantic coverage gap")
	}
	t.Logf("CLI, MCP and HTTP Explorer agreed on revision %s, path %s, SHA-256 and byte range [%d,%d). Explorer reported the semantic gap.",
		revision, source.Path, source.Range.StartByte, source.Range.EndByte)
}

func comparePublishedVittradeInventory(t *testing.T, ctx context.Context, stage *index.RevisionStage, oracle string) {
	t.Helper()
	f, err := os.Open(oracle)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	records := bufio.NewScanner(f)
	counts := map[string]int{}
	dart := 0
	var sourceBytes, dartBytes int64
	err = stage.VisitRevisionInventory(ctx, func(actual index.RevisionInventoryFile) error {
		if !records.Scan() {
			return fmt.Errorf("extra or unreadable inventory entry %d", actual.Entry)
		}
		var expected struct {
			Path, SHA256 string
			Bytes        int64 `json:"bytes"`
		}
		if err := json.Unmarshal(records.Bytes(), &expected); err != nil {
			return err
		}
		if actual.Path != expected.Path || actual.Bytes != expected.Bytes {
			return fmt.Errorf("mismatched Git identity at inventory entry %d", actual.Entry)
		}
		if actual.Exclusion == "" {
			if actual.SHA256 != expected.SHA256 {
				return fmt.Errorf("wrong Git content hash at entry %d", actual.Entry)
			}
			sourceBytes += actual.Bytes
			if strings.HasSuffix(actual.Path, ".dart") {
				dart++
				dartBytes += actual.Bytes
			}
		} else if actual.SHA256 != "" {
			return fmt.Errorf("excluded entry %d returned a content hash", actual.Entry)
		}
		counts[actual.Exclusion]++
		return nil
	})
	if err != nil || records.Scan() || records.Err() != nil || counts[""] != 4093 || counts["binary"] != 83 ||
		counts["content_policy"] != 6 || dart != 3618 || sourceBytes != 36497998 {
		t.Fatalf("owner inventory did not match Git oracle: %v, Dart=%d bytes=%d err=%v", counts, dart, sourceBytes, err)
	}
	t.Logf("published revision oracle: 4182 entries, admitted Dart=%d bytes=%d, authorized bytes=%d, exclusions: binary=%d policy=%d",
		dart, dartBytes, sourceBytes, counts["binary"], counts["content_policy"])
}

func TestLargeIncrementalMatchesRebuild(t *testing.T) {
	source, git := os.Getenv("MCE4D_XL04_CLI_COPY"), os.Getenv("MCE4D_XL04_GIT")
	if source == "" || git == "" {
		t.Skip("requires the isolated Vittrade copy and installed Git for Windows")
	}
	if !filepath.IsAbs(source) || filepath.Base(source) != "repo" ||
		!strings.HasPrefix(filepath.Base(filepath.Dir(source)), "20261125-xl00-") {
		t.Fatal("invalid isolated Vittrade source")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	root := t.TempDir()
	deltaRepo, coldRepo := filepath.Join(root, "delta"), filepath.Join(root, "cold")
	command := func(args ...string) string {
		t.Helper()
		prefix := []string{"--no-optional-locks", "--no-replace-objects", "--no-lazy-fetch", "-c", "core.hooksPath=NUL",
			"-c", "user.name=Maps fixture", "-c", "user.email=fixture@example.invalid"}
		cmd := exec.CommandContext(ctx, git, append(prefix, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_COUNT=0", "GIT_TERMINAL_PROMPT=0")
		reply, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("isolated Git %s: %v %s", args[0], err, reply)
		}
		return strings.TrimSpace(string(reply))
	}
	const base = "1814ac67548595121026d86cb02d2d61cdb005af"
	command("clone", "--local", "--no-hardlinks", "--no-checkout", "--", source, deltaRepo)
	if command("-C", deltaRepo, "rev-parse", "HEAD") != base {
		t.Fatal("copy is not the pinned revision")
	}
	command("-C", deltaRepo, "read-tree", base)
	const changedPath = "flutter_app/lib/main.dart"
	path := filepath.Join(deltaRepo, filepath.FromSlash(changedPath))
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	changed := []byte("void main() { print('maps_xl_delta_single_change'); }\n")
	if err := os.WriteFile(path, changed, 0600); err != nil {
		t.Fatal(err)
	}
	command("-C", deltaRepo, "add", "-f", "--", changedPath)
	command("-C", deltaRepo, "commit", "--no-gpg-sign", "--no-verify", "-m", "temporary XL05 fixture")
	next := command("-C", deltaRepo, "rev-parse", "HEAD")
	if command("-C", deltaRepo, "diff-tree", "--no-commit-id", "--name-only", "-r", base, next) != changedPath {
		t.Fatal("fixture differs by more than one tracked file")
	}
	const renamed = "flutter_app/lib/xl05_renamed.dart"
	const added = "flutter_app/lib/xl05_added.dart"
	const removed = "flutter_app/README.md"
	addedBytes := []byte("const xl05Added = 'temporary fixture';\n")
	if err := os.Rename(path, filepath.Join(deltaRepo, filepath.FromSlash(renamed))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deltaRepo, filepath.FromSlash(added)), addedBytes, 0600); err != nil {
		t.Fatal(err)
	}
	command("-C", deltaRepo, "rm", "--cached", "--", changedPath, removed)
	command("-C", deltaRepo, "add", "-f", "--", renamed, added)
	command("-C", deltaRepo, "commit", "--no-gpg-sign", "--no-verify", "-m", "temporary XL05 add remove rename")
	mixed := command("-C", deltaRepo, "rev-parse", "HEAD")
	command("clone", "--local", "--no-hardlinks", "--no-checkout", "--", deltaRepo, coldRepo)
	gitBytes, err := os.ReadFile(git)
	if err != nil {
		t.Fatal(err)
	}
	gitHash := fmt.Sprintf("%x", sha256.Sum256(gitBytes))
	testWindowsPackagedProfile(t, func(ctx context.Context, f windowsRevisionFixture) {
		limits := model.DefaultRuntimeConfig().Core
		runIndex := func(binding windowsRevisionTestBinding, oid string, want int) []byte {
			t.Helper()
			cmd := exec.CommandContext(ctx, filepath.Join(f.bin, "mce4d.exe"), "index", "--worktree-id", binding.worktree,
				"--profile-id", binding.profile, "--revision", oid)
			cmd.Env = append(os.Environ(), "MCE4D_HOME="+f.root, "MCE4D_WINDOWS_ROLE_IPC=1")
			raw, resources, err := measureRevisionCommand(ctx, f.root, 2<<30, cmd)
			if err != nil || want != 0 {
				var exit *exec.ExitError
				if want == 0 || !errors.As(err, &exit) || exit.ExitCode() != want {
					t.Fatalf("index %s wanted exit %d: %v %s", oid, want, err, raw)
				}
			}
			t.Logf("Windows resource sample revision=%s worktree=%s interval=%s %+v", oid, binding.worktree, revisionSampleInterval, resources)
			return raw
		}
		indexer := func(binding windowsRevisionTestBinding, oid string) []byte {
			return runIndex(binding, oid, 0)
		}
		targets := []string{deltaRepo, coldRepo}
		setPolicy := func(i int, epoch int64, denied []string) {
			t.Helper()
			scope := f.copies[i]
			rule := model.PolicyAdminRequest{WorktreeID: scope.worktree, ExpectedEpoch: epoch, Policy: model.PolicyConfig{
				SchemaVersion: 1, AllowedRoots: []string{targets[i]}, DeniedGlobs: denied, TrustedRulePaths: []string{},
				DependencyRoots: []string{}, AllowedExecutables: []model.AllowedExecutable{{Path: git, SHA256: gitHash}},
				MaxFileBytes: limits.MaxFileBytes, MaxSourceBytes: limits.MaxSourceBytesPerSnapshot, MaxOutputBytes: limits.MaxOutputBytes, SecretRulesVersion: "builtin-v1",
			}}
			raw, err := json.Marshal(rule)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := sqlite.SetWindowsCatalogPolicy(ctx, f.root, scope.worktree, raw); err != nil {
				t.Fatal(err)
			}
		}
		for i := range targets {
			setPolicy(i, 1, []string{})
		}
		indexer(f.copies[0], base)
		started := time.Now()
		deltaOutput := indexer(f.copies[0], next)
		deltaTime := time.Since(started)
		started = time.Now()
		noOpOutput := indexer(f.copies[0], next)
		noOpTime := time.Since(started)
		type observed struct {
			stats      index.RevisionStorageStats
			rows       []index.RevisionInventoryFile
			generation string
			hit        index.RevisionTextHit
			sample     []byte
		}
		read := func(binding windowsRevisionTestBinding, revision, expectedPath string) (out observed) {
			t.Helper()
			_, err := sqlite.ReadWindowsPublishedRevision(ctx, f.root, binding.worktree, binding.profile, func(p sqlite.WindowsRevisionPublication, stage *index.RevisionStage) error {
				if p.Revision != revision {
					return errors.New("unexpected active revision")
				}
				out.generation = p.Generation
				stats, err := stage.RevisionStorageStats(ctx)
				if err != nil {
					return err
				}
				out.stats = stats
				if err := stage.VisitRevisionInventory(ctx, func(row index.RevisionInventoryFile) error { out.rows = append(out.rows, row); return nil }); err != nil {
					return err
				}
				input := index.RevisionTextRequest{Query: "maps_xl_delta_single_change", Limit: 2, MaxChunks: 256}
				for i := 0; i < 32 && out.hit.Path == ""; i++ {
					page, err := stage.SearchRevisionText(ctx, input)
					if err != nil {
						return err
					}
					if len(page.Hits) > 0 {
						out.hit = page.Hits[0]
						break
					}
					if page.Next == nil {
						break
					}
					input.After = page.Next
				}
				if out.hit.Path != expectedPath || out.hit.SHA256 != fmt.Sprintf("%x", sha256.Sum256(changed)) {
					return fmt.Errorf("wrong indexed changed file: %+v", out.hit)
				}
				for _, file := range out.rows {
					if file.Exclusion != "" || file.Bytes < 8 || file.Path == expectedPath {
						continue
					}
					data, err := stage.ReadSourceRange(ctx, index.RevisionSourceRangeRequest{Path: file.Path, FileSHA256: file.SHA256, End: 8})
					if err != nil {
						return err
					}
					out.sample = data.Data
					break
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			return out
		}
		delta := read(f.copies[0], next, changedPath)
		indexer(f.copies[1], mixed)
		mixedCold := read(f.copies[1], mixed, renamed)
		started = time.Now()
		coldOutput := indexer(f.copies[1], next)
		coldTime := time.Since(started)
		cold := read(f.copies[1], next, changedPath)
		if !bytes.Contains(deltaOutput, []byte(delta.generation)) || !bytes.Contains(noOpOutput, []byte(delta.generation)) ||
			bytes.Contains(noOpOutput, []byte("phase=staging")) ||
			!bytes.Contains(noOpOutput, []byte("git_shadow_bytes=0 git_tree_bytes=0 blob_reads=0 blob_bytes=0")) {
			t.Fatal("same revision unexpectedly rewrote the index")
		}
		if delta.stats.PhysicalSourceBytes != int64(len(changed)) || delta.stats.FTSDocuments != 1 || delta.stats.ReusedFiles != 4092 ||
			cold.stats.ReusedFiles != 0 || cold.stats.PhysicalSourceBytes <= delta.stats.PhysicalSourceBytes ||
			!slices.Equal(delta.rows, cold.rows) || delta.hit != cold.hit || !bytes.Equal(delta.sample, cold.sample) || len(delta.sample) == 0 {
			t.Fatalf("delta differs from clean rebuild: delta=%+v cold=%+v rows=%d/%d", delta.stats, cold.stats, len(delta.rows), len(cold.rows))
		}
		workspace := exec.CommandContext(ctx, filepath.Join(f.bin, "mce4d.exe"), "--worktree-id", f.copies[0].worktree, "--profile-id", f.copies[0].profile,
			"query", "status", "--input-json", "-")
		workspace.Env = append(os.Environ(), "MCE4D_HOME="+f.root, "MCE4D_WINDOWS_ROLE_IPC=1")
		workspace.Stdin = strings.NewReader(`{"verify":"workspace"}`)
		raw, _ := workspace.Output()
		if !bytes.Contains(raw, []byte(`"freshness":{"status":"unknown"`)) {
			t.Fatal("pinned revision claimed live workspace equality")
		}
		t.Logf("native delta writes %d source bytes and %d FTS row, reuses %d sources. Clean rebuild writes %d bytes and %d FTS rows. %d inventory rows and exact reads agree.",
			delta.stats.PhysicalSourceBytes, delta.stats.FTSDocuments, delta.stats.ReusedFiles, cold.stats.PhysicalSourceBytes, cold.stats.FTSDocuments, len(delta.rows))
		t.Logf("CLI duration delta=%s clean=%s no-op=%s, including the protected Git shadow", deltaTime, coldTime, noOpTime)
		for i, output := range [][]byte{deltaOutput, coldOutput, noOpOutput} {
			lines := bytes.Split(bytes.TrimSpace(output), []byte("\n"))
			t.Logf("CLI counters run %d: %s", i, lines[len(lines)-1])
		}
		indexer(f.copies[0], mixed)
		mixedDelta := read(f.copies[0], mixed, renamed)
		if mixedDelta.stats.PhysicalSourceBytes != int64(len(addedBytes)) || mixedDelta.stats.FTSDocuments != 1 ||
			mixedDelta.stats.ReusedFiles != 4092 || mixedCold.stats.ReusedFiles != 0 ||
			!slices.Equal(mixedDelta.rows, mixedCold.rows) || mixedDelta.hit != mixedCold.hit {
			t.Fatalf("add/delete/rename differs from clean rebuild: delta=%+v cold=%+v", mixedDelta.stats, mixedCold.stats)
		}
		var sawAdded, sawRename bool
		for _, row := range mixedDelta.rows {
			switch row.Path {
			case changedPath, removed:
				t.Fatal("removed path survived into the new revision")
			case added:
				sawAdded = true
			case renamed:
				sawRename = true
			}
		}
		if !sawAdded || !sawRename {
			t.Fatal("added or renamed path missing")
		}
		t.Logf("add/delete/rename matched clean rebuild, wrote %d source bytes and reused the renamed content", mixedDelta.stats.PhysicalSourceBytes)
		for i := range targets {
			setPolicy(i, 2, []string{added})
			_, err := sqlite.ReadWindowsPublishedRevision(ctx, f.root, f.copies[i].worktree, f.copies[i].profile,
				func(sqlite.WindowsRevisionPublication, *index.RevisionStage) error {
					t.Fatal("revoked generation remained readable")
					return nil
				})
			if !errors.Is(err, sqlite.ErrRevisionStale) {
				t.Fatalf("changed policy did not invalidate old generation: %v", err)
			}
			indexer(f.copies[i], mixed)
		}
		policyDelta := read(f.copies[0], mixed, renamed)
		policyCold := read(f.copies[1], mixed, renamed)
		if !slices.Equal(policyDelta.rows, policyCold.rows) || policyDelta.hit != policyCold.hit ||
			policyDelta.stats != policyCold.stats || policyDelta.stats.ReusedFiles != 0 ||
			policyDelta.stats.PhysicalSourceBytes != mixedCold.stats.PhysicalSourceBytes-int64(len(addedBytes)) {
			t.Fatalf("changed policy differs from clean rebuild: %+v vs %+v", policyDelta.stats, policyCold.stats)
		}
		runIndex(f.copies[0], strings.Repeat("f", 40), 3)
		if stillActive := read(f.copies[0], mixed, renamed); stillActive.generation != policyDelta.generation {
			t.Fatal("missing commit changed the current publication")
		}
		t.Log("policy revocation, isolated profiles, backwards revision and missing commit left the expected generation readable")
	}, deltaRepo, coldRepo)
}

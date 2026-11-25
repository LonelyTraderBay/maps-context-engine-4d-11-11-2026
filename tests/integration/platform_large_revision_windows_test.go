package integration

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/model"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/policy"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/runtime"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/store/sqlite"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/store/sqlite/index"
)

type windowsRevisionFixture struct {
	bin, root, target, worktree, profile, second, secondProfile string
}

func TestLargeRevisionOwner(t *testing.T) {
	testWindowsPackagedProfile(t, func(ctx context.Context, f windowsRevisionFixture) {
		testWindowsLargeRevisionOwner(t, ctx, f.root, f.worktree, f.profile)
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
	if _, err := read(revision); !errors.Is(err, os.ErrNotExist) {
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
		jobDir := filepath.Join(base, "revision-"+f.profile, "job-"+oldBinding)
		if _, err := os.Stat(filepath.Join(jobDir, "data", "revision.sqlite")); err != nil {
			t.Fatalf("GC report-only changed old generation: %v", err)
		}
		removed, err := sqlite.CollectWindowsSupersededRevision(ctx, f.root, f.worktree, f.profile, oldBinding, true)
		if err != nil || !removed.Eligible || !removed.Removed {
			t.Fatalf("GC apply: %+v, %v", removed, err)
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

package compose

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/catalog"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/inventory"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/model"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/paths"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/policy"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/ports"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/runtime"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/snapshot"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/store/sqlite"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/store/sqlite/index"
	"golang.org/x/sys/windows"
)

func TestWindowsWatchDefersSourceDrift(t *testing.T) {
	drift := fmt.Errorf("revalidate: %w", errors.Join(errWindowsSnapshotChanged, inventory.ErrCaptureChanged))
	for _, scenario := range []struct {
		name         string
		phase        int
		watch        bool
		drift        error
		wantDeferred bool
		wantState    string
	}{
		{"before staging", 1, true, drift, true, ""},
		{"after staging", 2, true, drift, true, "CANCELLED"},
		{"mixed authority failure", 1, true, errors.Join(drift, ErrScopeChanged), false, ""},
		{"one shot", 1, false, drift, false, ""},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			ctx, stop := context.WithTimeout(context.Background(), 15*time.Second)
			defer stop()
			store, db, writer, capture, job := newWindowsDriftFixture(t, ctx)
			const name = "main.go"
			freeze := func(body string) *snapshot.Snapshot {
				t.Helper()
				file, err := snapshot.NewFile(name, []byte(body), int(capture.maxBytes))
				if err != nil {
					t.Fatal(err)
				}
				hash, size := file.ContentHash(), int64(file.Len())
				binding := capture.scope.Binding
				manifest := model.CaptureManifest{SchemaVersion: 1, WorktreeID: binding.WorktreeID, ProfileID: binding.ProfileID,
					PolicyDigest: binding.PolicyDigest, ProviderDigest: binding.Profile.ProviderDigest, DependencyInputDigests: []string{},
					Files: []model.ManifestFile{{Path: name, Status: "captured", ContentHash: &hash, ByteLength: &size}}}
				frozen, err := snapshot.Freeze(manifest, []snapshot.File{file}, windowsManifestLimit, capture.maxBytes)
				if err != nil {
					t.Fatal(err)
				}
				return frozen
			}
			const oldBody = "package fixture\nfunc Value() int { return 1 }\n"
			const newBody = "package fixture\nfunc Value() int { return 3 }\n"
			old := freeze(oldBody)
			stale := freeze("package fixture\nfunc Value() int { return 2 }\n")
			latest := freeze(newBody)
			revalidate := func(ctx context.Context, _ *snapshot.Snapshot) error { return ctx.Err() }
			baseline, err := capture.publish(ctx, store, writer, job, old, false, "", nil, nil, revalidate, nil)
			if err != nil {
				t.Fatal(err)
			}
			checkSource := func(id, body string) {
				t.Helper()
				got, err := store.ReadPublishedFile(ctx, index.PublishedFileRequest{ProfileID: capture.scope.Binding.ProfileID,
					Path: name, Scanner: capture.scanner, MaxFileBytes: int(capture.maxBytes), MaxManifestBytes: windowsManifestLimit,
					AuthorizeGeneration: capture.authorizeGeneration,
					AuthorizePath:       func(ctx context.Context, _, name, _ string, _ int64) error { return capture.authorizePath(ctx, name) }})
				if err != nil || got.GenerationID != id || string(got.Bytes) != body {
					t.Fatalf("active source = %s %q, want %s %q: %v", got.GenerationID, got.Bytes, id, body, err)
				}
			}
			generation, err := nativeOperationID()
			if err != nil {
				t.Fatal(err)
			}
			var deferred bool
			var signal *bool
			if scenario.watch {
				signal = &deferred
			}
			calls := 0
			_, err = capture.publish(ctx, store, writer, job, stale, false, generation, nil, nil,
				func(ctx context.Context, frozen *snapshot.Snapshot) error {
					calls++
					if calls == scenario.phase && frozen.Manifest().SnapshotDigest != latest.Manifest().SnapshotDigest {
						return scenario.drift
					}
					return ctx.Err()
				}, signal)
			if scenario.wantDeferred && err != nil || !scenario.wantDeferred && !errors.Is(err, scenario.drift) || deferred != scenario.wantDeferred {
				t.Fatalf("drift at call %d: deferred=%v, err=%v", calls, deferred, err)
			}
			if calls != scenario.phase {
				t.Fatalf("revalidation ran %d times, want %d", calls, scenario.phase)
			}
			var state string
			err = db.QueryRowContext(ctx, "SELECT state FROM generations WHERE generation_id = ?", generation).Scan(&state)
			if scenario.wantState == "" && !errors.Is(err, sql.ErrNoRows) || scenario.wantState != "" && (err != nil || state != scenario.wantState) {
				t.Fatalf("drift generation state = %q, want %q: %v", state, scenario.wantState, err)
			}
			checkSource(baseline.GenerationID, oldBody)
			if scenario.wantDeferred {
				next, err := capture.publish(ctx, store, writer, job, latest, false, "", nil, nil, revalidate, nil)
				if err != nil || next.GenerationID == baseline.GenerationID || next.GenerationID == generation {
					t.Fatalf("retry published %q: %v", next.GenerationID, err)
				}
				checkSource(next.GenerationID, newBody)
			}
		})
	}
}

func TestWindowsCaptureChangedRequiresEveryCauseToBeDrift(t *testing.T) {
	for _, other := range []error{ErrScopeChanged, context.DeadlineExceeded, index.ErrAfterCommit, index.ErrGenerationConflict, io.ErrUnexpectedEOF} {
		err := fmt.Errorf("provider result: %w", errors.Join(inventory.ErrWalkChanged, errors.Join(errWindowsSnapshotChanged, other)))
		if windowsCaptureChanged(err) {
			t.Errorf("mixed result suppressed %v", other)
		}
	}
}

func newWindowsDriftFixture(t *testing.T, ctx context.Context) (*index.Store, *sql.DB, *runtime.Writer, windowsIndexCapture, string) {
	t.Helper()
	const worktree, job = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	const maxBytes = 1 << 20
	path := filepath.Join(t.TempDir(), "private")
	owner, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	descriptor, err := runtime.WindowsPrivateDescriptor(owner.User.Sid)
	if err != nil {
		t.Fatal(err)
	}
	attributes := windows.SecurityAttributes{SecurityDescriptor: descriptor}
	attributes.Length = uint32(unsafe.Sizeof(attributes))
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.CreateDirectory(name, &attributes); err != nil {
		t.Fatal(err)
	}
	root, err := paths.OpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	closeFixture := func(close func() error) {
		t.Cleanup(func() {
			if err := close(); err != nil {
				t.Error(err)
			}
		})
	}
	closeFixture(root.Close)
	lease, err := runtime.AcquireLifecycle(ctx, root, worktree, ports.ExclusiveLease, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	closeFixture(lease.Close)
	writer, err := runtime.AcquireWriter(ctx, lease, job, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	closeFixture(writer.Close)
	dsn := (&url.URL{Scheme: "file", Path: "/" + filepath.ToSlash(filepath.Join(path, "index.sqlite"))}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	closeFixture(db.Close)
	if _, err := index.InitializeWithWriter(ctx, db, worktree, lease, writer, job); err != nil {
		t.Fatal(err)
	}
	store, err := index.Open(ctx, db, db, worktree, lease)
	if err != nil {
		t.Fatal(err)
	}
	profile := &model.GoProfile{SchemaVersion: 1, Language: "go", Goos: "windows", Goarch: "amd64", ModuleMode: "readonly", AnalysisMode: "syntax",
		ProviderDigest: strings.Repeat("a", 64), ToolchainDigest: strings.Repeat("b", 64), BuildTags: []string{}, ModuleRoots: []string{"."}, DependencyRoots: []string{}}
	profileID, err := model.ProfileDigest(profile, maxBytes)
	if err != nil {
		t.Fatal(err)
	}
	scanner, err := policy.NewScanner(maxBytes)
	if err != nil {
		t.Fatal(err)
	}
	capture := windowsIndexCapture{scope: sqlite.WindowsIndexScope{Binding: catalog.Binding{WorktreeID: worktree, ProfileID: profileID,
		Profile: profile, PolicyDigest: strings.Repeat("c", 64), PolicyEpoch: 1}, Check: func(ctx context.Context) error {
		return lease.Check(ctx, worktree, ports.SharedLease)
	}}, scanner: scanner, maxBytes: maxBytes}
	return store, db, writer, capture, job
}

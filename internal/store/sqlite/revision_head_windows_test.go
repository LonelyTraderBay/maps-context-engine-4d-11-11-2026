//go:build windows

package sqlite

import (
	"context"
	"errors"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/store/sqlite/index"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestWindowsRevisionHeadConfirmsOldOrNew(t *testing.T) {
	for _, boundary := range []string{"prepared-file", "published-name"} {
		t.Run(boundary, func(t *testing.T) {
			ctrl := windowsTestControl(t, "")
			ctrl.scope = "44444444-4444-4444-8444-444444444444"
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			authorize := func(ctx context.Context) error { return ctx.Err() }
			old, next := windowsRevisionHeadFixture(ctrl)
			if err := ctrl.writeRevisionHead(ctx, "", old, authorize, nil); err != nil {
				t.Fatal(err)
			}
			observed, digest, err := ctrl.readRevisionHead(ctx, old.Profile)
			if err != nil || observed != old || len(digest) != 64 {
				t.Fatalf("baseline head %#v, %q, %v", observed, digest, err)
			}
			if err := ctrl.writeRevisionHead(ctx, strings.Repeat("0", 64), next, authorize, nil); !errors.Is(err, ErrStateChanged) {
				t.Fatalf("stale expected head: %v", err)
			}
			killed, stop := context.WithCancel(ctx)
			defer stop()
			err = ctrl.writeRevisionHead(killed, digest, next, authorize, func(at string) {
				if at == boundary {
					stop()
				}
			})
			if err == nil {
				t.Fatal("interrupted publication reported success")
			}
			got, _, err := ctrl.readRevisionHead(ctx, old.Profile)
			wanted := old
			if boundary == "published-name" {
				wanted = next
			}
			if err != nil || got != wanted {
				t.Fatalf("after %s got %#v, want %#v, error %v", boundary, got, wanted, err)
			}
			if _, _, err := ctrl.readRevisionHead(ctx, strings.Repeat("f", 64)); !errors.Is(err, ErrProfileDenied) {
				t.Fatalf("head from unrelated profile was accepted: %v", err)
			}
		})
	}
}

func TestWindowsRevisionHeadRechecksBeforeRename(t *testing.T) {
	ctrl := windowsTestControl(t, "")
	ctrl.scope = "44444444-4444-4444-8444-444444444444"
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	permitted := true
	authorize := func(ctx context.Context) error {
		if !permitted {
			return ErrProfileDenied
		}
		return ctx.Err()
	}
	old, next := windowsRevisionHeadFixture(ctrl)
	if err := ctrl.writeRevisionHead(ctx, "", old, authorize, nil); err != nil {
		t.Fatal(err)
	}
	_, expected, err := ctrl.readRevisionHead(ctx, old.Profile)
	if err != nil {
		t.Fatal(err)
	}
	err = ctrl.writeRevisionHead(ctx, expected, next, authorize, func(boundary string) {
		if boundary == "prepared-file" {
			permitted = false
		}
	})
	if !errors.Is(err, ErrProfileDenied) {
		t.Fatalf("missing authorization error: %v", err)
	}
	got, digest, err := ctrl.readRevisionHead(ctx, old.Profile)
	if err != nil || got != old || digest != expected {
		t.Fatalf("head changed after authority was revoked: generation=%s, err=%v", got.Generation, err)
	}
}

func windowsRevisionHeadFixture(ctrl windowsMaintenanceFiles) (windowsRevisionHead, windowsRevisionHead) {
	old := windowsRevisionHead{
		Version: 1, Installation: ctrl.profile, Worktree: ctrl.scope, Profile: strings.Repeat("d", 64),
		Policy: strings.Repeat("c", 64), PolicyEpoch: 1, Revision: strings.Repeat("2", 40),
		Generation: "11111111-1111-4111-8111-111111111111",
		Binding:    strings.Repeat("a", 64), ProofRoot: strings.Repeat("b", 64), DatabaseSize: 1024,
		CatalogIncarnation: "33333333-3333-4333-8333-333333333333",
		IndexIncarnation:   "77777777-7777-4777-8777-777777777777",
		BindingRevision:    1, ConfigDigest: strings.Repeat("f", 64),
		Manifest: index.RevisionManifest{Digest: strings.Repeat("e", 64)},
	}
	next := old
	next.Generation = "55555555-5555-4555-8555-555555555555"
	next.Revision = strings.Repeat("3", 40)
	next.Binding = strings.Repeat("e", 64)
	return old, next
}

func TestWindowsRevisionHeadProcessCrash(t *testing.T) {
	for _, point := range []string{"prepared-file", "published-name"} {
		t.Run(point, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			ctrl := windowsTestControl(t, "")
			ctrl.scope = "44444444-4444-4444-8444-444444444444"
			old, next := windowsRevisionHeadFixture(ctrl)
			authorize := func(ctx context.Context) error { return ctx.Err() }
			if err := ctrl.writeRevisionHead(ctx, "", old, authorize, nil); err != nil {
				t.Fatal(err)
			}
			path, err := ctrl.control.CanonicalPath()
			if err != nil {
				t.Fatal(err)
			}
			binary, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			child := exec.CommandContext(ctx, binary, "-test.run=^TestWindowsRevisionHeadProcessWorker$")
			child.Env = append(os.Environ(), "MCE4D_WIN_REVISION_HEAD_FIXTURE="+path, "MCE4D_WIN_REVISION_HEAD_POINT="+point)
			raw, err := child.CombinedOutput()
			var exited *exec.ExitError
			if !errors.As(err, &exited) || exited.ExitCode() != 79 {
				t.Fatalf("child failed to reach %s: %v %s", point, err, raw)
			}
			got, digest, err := ctrl.readRevisionHead(ctx, old.Profile)
			if err != nil {
				t.Fatal(err)
			}
			if point == "prepared-file" {
				if got != old {
					t.Fatalf("prepared generation became visible: %s", got.Generation)
				}
				if err := ctrl.writeRevisionHead(ctx, digest, next, authorize, nil); err != nil {
					t.Fatal(err)
				}
				got, _, err = ctrl.readRevisionHead(ctx, old.Profile)
			}
			if err != nil || got != next {
				t.Fatalf("published generation did not reconcile: %s, %v", got.Generation, err)
			}
		})
	}
}

func TestWindowsRevisionHeadProcessWorker(t *testing.T) {
	path, point := os.Getenv("MCE4D_WIN_REVISION_HEAD_FIXTURE"), os.Getenv("MCE4D_WIN_REVISION_HEAD_POINT")
	if path == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	ctrl := windowsTestControl(t, path)
	ctrl.scope = "44444444-4444-4444-8444-444444444444"
	old, next := windowsRevisionHeadFixture(ctrl)
	got, expected, err := ctrl.readRevisionHead(ctx, old.Profile)
	if err != nil || got != old {
		t.Fatalf("unexpected starting generation: %s, %v", got.Generation, err)
	}
	err = ctrl.writeRevisionHead(ctx, expected, next, func(ctx context.Context) error { return ctx.Err() }, func(boundary string) {
		if boundary == point {
			os.Exit(79)
		}
	})
	t.Fatalf("worker exited without reaching %q: %v", point, err)
}

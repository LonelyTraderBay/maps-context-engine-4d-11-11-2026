package compose

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/app"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/inventory"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/policy"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/store/sqlite"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/store/sqlite/index"
)

type NativeRevisionProgress struct {
	JobID, Revision, Phase, GenerationID        string
	InventoryComplete                           bool
	EnumeratedFiles, IndexedFiles, IndexedBytes int64
}

// RunWindowsRevisionIndex is the explicit commit-only path. The normal
// working-tree index and Watch retain their separate capture contract.
func RunWindowsRevisionIndex(ctx context.Context, installation, selected, worktree, profile, revision string, cpus int,
	progress func(NativeRevisionProgress) error) error {
	if ctx == nil || progress == nil || selected != "" && selected != filepath.Join(installation, "runtime.json") {
		return sqlite.ErrProfileInput
	}
	startup, cancel := context.WithTimeout(ctx, 15*time.Second)
	pools, err := sqlite.OpenWindowsRevisionAuthority(startup, installation, worktree, profile)
	if err != nil {
		cancel()
		return err
	}
	runtimeConfig, err := app.NewRuntimeConfigService(startup, windowsInspectionConfig{pools: pools}, cpus)
	err = errors.Join(err, pools.Close())
	cancel()
	if err != nil {
		return err
	}
	cfg, _, err := runtimeConfig.StartupConfig()
	if err != nil {
		return err
	}
	indexCtx, stop := context.WithTimeout(ctx, time.Duration(cfg.Core.IndexTimeoutMs)*time.Millisecond)
	defer stop()
	budget := cfg.Core.MaxWorktreeCacheBytes / 2
	if budget < 1 {
		return app.ErrCoreLimit
	}
	request := sqlite.WindowsRevisionRequest{Installation: installation, Worktree: worktree, Profile: profile, Revision: revision, MaxDatabaseBytes: budget}
	publication, err := sqlite.RunWindowsRevisionPublication(indexCtx, request, func(scope sqlite.WindowsRevisionBuildScope) (manifest index.RevisionManifest, err error) {
		maxFile := int(min(cfg.Core.MaxFileBytes, scope.Binding.Policy.MaxFileBytes))
		err = scope.WithGit(indexCtx, budget, func(input sqlite.WindowsRevisionGit) error {
			var captureErr error
			manifest, captureErr = scope.Stage.CaptureRevision(indexCtx, index.RevisionCaptureInput{Tree: input.Tree,
				Open: input.OpenObject, Proof: input.Proof, MaxFileBytes: maxFile, Authorize: scope.Check, FinishTree: input.FinishTree,
				Progress: func(p index.RevisionCaptureProgress) error {
					phase := "staging"
					if p.InventoryComplete {
						phase = "sealing"
					}
					return progress(NativeRevisionProgress{JobID: scope.Digest, Revision: revision, Phase: phase, InventoryComplete: p.InventoryComplete,
						EnumeratedFiles: p.Entries, IndexedFiles: p.SourceFiles, IndexedBytes: p.SourceBytes})
				},
			})
			return captureErr
		})
		return manifest, err
	})
	if err != nil {
		switch {
		case indexCtx.Err() != nil:
			return errors.Join(indexCtx.Err(), err)
		case errors.Is(err, sqlite.ErrGitObjectAuthority), errors.Is(err, inventory.ErrRevisionObjectMissing):
			return errors.Join(app.ErrCoreUnsupported, err)
		case errors.Is(err, policy.ErrContentLimit):
			return errors.Join(app.ErrCoreLimit, err)
		default:
			return err
		}
	}
	return progress(NativeRevisionProgress{JobID: publication.Job, Revision: publication.Revision, Phase: "published",
		GenerationID: publication.Generation, InventoryComplete: true, EnumeratedFiles: publication.Manifest.Entries,
		IndexedFiles: publication.Manifest.SourceFiles, IndexedBytes: publication.Manifest.SourceBytes})
}

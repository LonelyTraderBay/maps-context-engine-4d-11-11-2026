package sqlite

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/model"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/paths"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/ports"
)

type WindowsRevisionCollection struct {
	Eligible, Removed bool
}

// CollectWindowsSupersededRevision reclaims one authenticated job whose policy,
// binding or incarnation has been retired. It preserves the
// active head and every job that remains readable or resumable in scope.
func CollectWindowsSupersededRevision(ctx context.Context, installation, worktree, profile, binding string, apply bool) (WindowsRevisionCollection, error) {
	if !model.ValidDigest(profile) || !model.ValidDigest(binding) {
		return WindowsRevisionCollection{}, ErrProfileInput
	}
	return withWindowsStoreWriter(ctx, installation, "worktree", worktree, "index\x00"+profile, ports.ExclusiveLease, 5*time.Second,
		func(o windowsStoreMaintenance) (out WindowsRevisionCollection, resultErr error) {
			observed, err := o.readIndexBinding(ctx, profile)
			if err != nil {
				return out, err
			}
			slot, err := o.files.readWindowsWorktreeStage(ctx)
			if err != nil {
				return out, err
			}
			root, err := paths.OpenRoot(installation)
			if err != nil {
				return out, err
			}
			defer func() { resultErr = errors.Join(resultErr, root.Close()) }()
			config := o.catalogControl
			config.control = root
			options, err := windowsRevisionConfig(ctx, config)
			if err != nil {
				return out, err
			}
			scope := windowsRevisionScope{o.files, observed, slot.IndexIncarnation, options.digest}
			check := func(ctx context.Context) error {
				if err := errors.Join(ctx.Err(), o.check(), o.files.checkServe(ctx, "")); err != nil {
					return err
				}
				digest, err := windowsRevisionConfig(ctx, config)
				if err != nil || digest != options {
					return errors.Join(ErrStateChanged, err)
				}
				return nil
			}
			return scope.collect(ctx, binding, apply, check)
		})
}

func (s windowsRevisionScope) collect(ctx context.Context, binding string, apply bool, check func(context.Context) error) (out WindowsRevisionCollection, resultErr error) {
	if err := check(ctx); err != nil {
		return out, err
	}
	profile, err := s.profileFolder(ctx, false)
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	defer func() { resultErr = errors.Join(resultErr, profile.control.Close()) }()
	active, _, err := profile.readRevisionHead(ctx, s.Binding.ProfileID)
	if err != nil || active.Binding == binding {
		return out, err
	}
	retired, receipt, err := profile.readRevisionRecord(ctx, windowsRevisionGCName, s.Binding.ProfileID)
	if err != nil {
		return out, err
	}
	leaf := "job-" + binding
	job, err := windowsRevisionFolder(ctx, profile, leaf, profile.acl, false)
	if errors.Is(err, os.ErrNotExist) {
		return WindowsRevisionCollection{Eligible: retired.Binding == binding, Removed: retired.Binding == binding}, nil
	}
	if err != nil {
		return out, err
	}
	draft, present, err := job.readRevisionRecord(ctx, windowsRevisionDraftName, s.Binding.ProfileID)
	if err := errors.Join(err, job.control.Close()); err != nil {
		return out, err
	}
	if retired.Binding == binding {
		if present != "" && retired != draft {
			return out, ErrStoreRecoveryRequired
		}
		draft = retired
	} else if present == "" || draft.Binding != binding {
		return out, ErrStoreRecoveryRequired
	}
	// A user can later restore the same ignore configuration. Do not
	// retire a job solely because the current ignore fingerprint differs.
	if draft.CatalogIncarnation == s.Binding.CatalogIncarnation && draft.IndexIncarnation == s.IndexIncarnation &&
		draft.BindingRevision == s.Binding.BindingRevision && draft.PolicyEpoch == s.Binding.PolicyEpoch {
		return out, nil
	}
	out.Eligible = true
	if !apply {
		return out, check(ctx)
	}
	if retired.Binding != binding {
		if receipt != "" {
			other, err := profile.control.OpenDirectory("job-" + retired.Binding)
			if err == nil {
				return out, errors.Join(ErrStoreRecoveryRequired, other.Close())
			}
			if !errors.Is(err, os.ErrNotExist) {
				return out, errors.Join(ErrStoreRecoveryRequired, err)
			}
		}
		raw, err := json.Marshal(draft)
		if err != nil {
			return out, err
		}
		dir, err := profile.directory(ctx)
		if err != nil {
			return out, err
		}
		defer func() { resultErr = errors.Join(resultErr, dir.Close()) }()
		sd, err := profile.acl.descriptor()
		if err != nil {
			return out, err
		}
		if err := profile.publishChecked(ctx, dir, sd, windowsRevisionGCName, raw, receipt != "", check, nil); err != nil {
			return out, err
		}
	}
	if err := check(ctx); err != nil {
		return out, err
	}
	if err := paths.RemoveWindowsOwnedTree(ctx, profile.control, leaf); err != nil {
		return out, err
	}
	out.Removed = true
	return out, check(ctx)
}

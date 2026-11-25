package sqlite

import (
	"context"
	"errors"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/model"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/store/sqlite/index"
)

func (s windowsRevisionScope) openRevisionByBinding(ctx context.Context, profile windowsMaintenanceFiles, binding string,
	check func(context.Context, string) error) (_ *windowsSealedRevision, _ windowsRevisionHead, resultErr error) {
	if !model.ValidDigest(binding) {
		return nil, windowsRevisionHead{}, ErrProfileInput
	}
	job, err := windowsRevisionFolder(ctx, profile, "job-"+binding, profile.acl, false)
	if err != nil {
		return nil, windowsRevisionHead{}, errors.Join(ErrStoreRecoveryRequired, err)
	}
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(resultErr, job.control.Close())
		}
	}()
	head, receipt, err := job.readRevisionRecord(ctx, windowsRevisionSealName, s.Binding.ProfileID)
	if err != nil || receipt == "" || head.Binding != binding || !s.matches(head) {
		return nil, windowsRevisionHead{}, errors.Join(ErrStoreRecoveryRequired, err)
	}
	data, err := windowsRevisionFolder(ctx, job, "data", windowsControlACL{owner: job.acl.owner, inheritOwner: true}, false)
	if err != nil {
		return nil, windowsRevisionHead{}, errors.Join(ErrStoreRecoveryRequired, err)
	}
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(resultErr, data.control.Close())
		}
	}()
	sealed, err := openWindowsSealedRevisionDatabase(ctx, data.control, head.proof(), data.acl.check, check)
	if err != nil {
		return nil, windowsRevisionHead{}, err
	}
	release := sealed.close
	sealed.close = func() error { return errors.Join(release(), data.control.Close(), job.control.Close()) }
	return sealed, head, nil
}

// Reuse just the last opened physical generation. Raw ranges are flattened
// at capture time, so an origin reader never recursively opens other stores.
type windowsRevisionOrigins struct {
	scope   windowsRevisionScope
	profile windowsMaintenanceFiles
	check   func(context.Context, string) error
	store   *windowsSealedRevision
	binding string
	read    WindowsRevisionReadVolume
}

// Historical stores share the current worktree and catalog lease. Their
// handles still pass file and proof validation, and per-path policy checks
// remain in force. The enclosing transaction checks live owner authority.
func revisionHistoricalCheck(current func(context.Context, string) error) func(context.Context, string) error {
	return func(ctx context.Context, name string) error {
		if name == "" {
			return ctx.Err()
		}
		return current(ctx, name)
	}
}

func (o *windowsRevisionOrigins) use(ctx context.Context, binding string, action func(*index.RevisionStage) error) error {
	if o.binding != binding {
		if err := o.close(); err != nil {
			return err
		}
		store, _, err := o.scope.openRevisionByBinding(ctx, o.profile, binding, o.check)
		if err != nil {
			return err
		}
		o.store, o.binding = store, binding
	}
	return action(o.store.RevisionStage)
}

func (o *windowsRevisionOrigins) volume() WindowsRevisionReadVolume {
	v := o.read
	if o.store != nil {
		v.DatabaseBytes += o.store.disk.dataBytes
		v.ProofBytes += o.store.disk.proofBytes
	}
	return v
}

func (o *windowsRevisionOrigins) close() error {
	if o.store == nil {
		return nil
	}
	o.read = o.volume()
	err := o.store.close()
	o.store, o.binding = nil, ""
	return err
}

package sqlite

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"time"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/catalog"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/model"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/paths"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/policy"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/ports"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/store/sqlite/index"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/store/sqlite/records"
)

type WindowsRevisionRequest struct {
	Installation, Worktree, Profile, Revision string
	MaxDatabaseBytes                          int64
}

type WindowsRevisionBuildScope struct {
	Binding            catalog.Binding
	Target, CommonGit  *paths.Root
	LinkedGit, Digest  string
	Check              func(context.Context, string) error
	Stage              *index.RevisionStage
	SourceMaxFileBytes int64
	PreviousOID        string
	OpenPrevious       func(context.Context) (*index.RevisionStage, error)
	ResolveOrigin      index.RevisionOriginReader
	WithGit            func(context.Context, int64, func(WindowsRevisionGit) error) error
}

var ErrRevisionStale = errors.New("revision publication belongs to an older scope")
var ErrRevisionIndexActive = errors.New("explicit Git revision already owns the index scope")
var ErrRevisionNotPublished = errors.New("no active Git revision publication")
var ErrRevisionDraftSuperseded = errors.New("revision draft was superseded by another publication")

type WindowsRevisionPublication struct {
	Job                  string
	Revision, Generation string
	Manifest             index.RevisionManifest
	Reused               bool
	Scope                model.ScopeVector
	MaxOutputBytes       int64
}

type WindowsRevisionReadVolume struct {
	DatabaseBytes, ProofBytes int64
}

type windowsRevisionScope struct {
	Files                          windowsMaintenanceFiles
	Binding                        catalog.Binding
	IndexIncarnation, ConfigDigest string
}

func (s windowsRevisionScope) headFor(revision string) windowsRevisionHead {
	binding := s.Binding
	head := windowsRevisionHead{
		Version: 1, Installation: s.Files.profile, Worktree: binding.WorktreeID, Profile: binding.ProfileID,
		Policy: binding.PolicyDigest, PolicyEpoch: binding.PolicyEpoch, Revision: revision,
		CatalogIncarnation: binding.CatalogIncarnation, IndexIncarnation: s.IndexIncarnation,
		BindingRevision: binding.BindingRevision, ConfigDigest: s.ConfigDigest,
	}
	// No job-specific fields are populated yet. An operator may change the
	// execution budget and retry the exact same input.
	head.Binding = head.draftDigest()
	return head
}

func (s windowsRevisionScope) matches(head windowsRevisionHead) bool {
	head.Generation, head.ProofRoot, head.DatabaseSize, head.Manifest = "", "", 0, index.RevisionManifest{}
	head.ParentBinding = ""
	return head == s.headFor(head.Revision)
}

type windowsRevisionOptions struct {
	digest       string
	maxFileBytes int64
}

func windowsRevisionConfig(ctx context.Context, config windowsMaintenanceFiles) (windowsRevisionOptions, error) {
	const limit = 1 << 20
	data, present, err := readWindowsScopeFile(ctx, config, windowsGlobalIgnoreName, limit)
	if err != nil {
		return windowsRevisionOptions{}, err
	}
	ignoreDigest := windowsBytesDigest([]byte{0})
	if present {
		ignoreDigest = windowsBytesDigest(append([]byte{1}, data...))
	}
	defaults := model.DefaultRuntimeConfig().Core
	options := windowsRevisionOptions{digest: ignoreDigest, maxFileBytes: defaults.MaxFileBytes}
	raw, exists, err := readWindowsScopeConfig(ctx, config, limit)
	if err != nil || !exists {
		return options, err
	}
	// The worker count does not affect which source bytes can be captured.
	runtimeConfig, err := model.DecodeRuntimeConfigJSON(raw, limit, 1)
	if err != nil {
		return windowsRevisionOptions{}, err
	}
	options.maxFileBytes = runtimeConfig.Core.MaxFileBytes
	if options.maxFileBytes != defaults.MaxFileBytes {
		options.digest = windowsBytesDigest([]byte(ignoreDigest + ":" + strconv.FormatInt(options.maxFileBytes, 10)))
	}
	return options, nil
}

func (s windowsRevisionScope) profileFolder(ctx context.Context, create bool) (windowsMaintenanceFiles, error) {
	return windowsRevisionFolder(ctx, s.Files, "revision-"+s.Binding.ProfileID, s.Files.acl, create)
}

func windowsRevisionFolder(ctx context.Context, parent windowsMaintenanceFiles, name string, acl windowsControlACL, create bool) (windowsMaintenanceFiles, error) {
	if create {
		if err := createWindowsProfileDirectoryWithACL(ctx, parent.control, parent.acl, acl, name); err != nil && !errors.Is(err, ErrProfileExists) {
			return windowsMaintenanceFiles{}, err
		}
	}
	child, err := parent.openWindowsPoolDirectory(name)
	if err != nil {
		return windowsMaintenanceFiles{}, err
	}
	child.acl = acl
	dir, err := child.directory(ctx)
	if err == nil {
		err = dir.Close()
	}
	if err != nil {
		return windowsMaintenanceFiles{}, errors.Join(err, child.control.Close())
	}
	return child, nil
}

// RunWindowsRevisionPublication owns staging and publication for one pinned
// revision. The trusted builder must admit Git bytes under the supplied binding
// and policy before committing ranges, and return an independent manifest.
func RunWindowsRevisionPublication(ctx context.Context, req WindowsRevisionRequest,
	build func(WindowsRevisionBuildScope) (index.RevisionManifest, error)) (WindowsRevisionPublication, error) {
	return runWindowsRevisionPublication(ctx, req, build, nil)
}

func runWindowsRevisionPublication(ctx context.Context, req WindowsRevisionRequest,
	build func(WindowsRevisionBuildScope) (index.RevisionManifest, error), boundary func(string)) (WindowsRevisionPublication, error) {
	if !model.ValidDigest(req.Profile) || !validWindowsRevisionOID(req.Revision) ||
		req.MaxDatabaseBytes < 1 || build == nil {
		return WindowsRevisionPublication{}, ErrProfileInput
	}
	return withWindowsStoreWriter(ctx, req.Installation, "worktree", req.Worktree, "index\x00"+req.Profile,
		ports.SharedLease, 5*time.Second, func(o windowsStoreMaintenance) (out WindowsRevisionPublication, resultErr error) {
			binding, err := o.readIndexBinding(ctx, req.Profile)
			if err != nil {
				return out, err
			}
			slot, err := o.files.readWindowsWorktreeStage(ctx)
			if err != nil {
				return out, err
			}
			target, err := openWindowsApprovedRegistrationRoot(binding.CanonicalRoot, o.profile.TargetRoots)
			if err != nil {
				return out, err
			}
			defer func() { resultErr = errors.Join(resultErr, target.Close()) }()
			common, linked, err := openWindowsApprovedGitMetadata(target, o.profile.TargetRoots)
			if err != nil {
				return out, err
			}
			defer func() { resultErr = errors.Join(resultErr, common.Close()) }()
			installation, err := paths.OpenRoot(req.Installation)
			if err != nil {
				return out, err
			}
			defer func() { resultErr = errors.Join(resultErr, installation.Close()) }()
			config := o.catalogControl
			config.control = installation
			options, err := windowsRevisionConfig(ctx, config)
			if err != nil {
				return out, err
			}
			scope := windowsRevisionScope{o.files, binding, slot.IndexIncarnation, options.digest}
			check := func(ctx context.Context, path string) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				if path != "" {
					return policy.CheckConfiguredPath(path, binding.Policy.DeniedGlobs)
				}
				return errors.Join(o.check(), o.files.checkServe(ctx, ""), binding.VerifyRoots(target, common, linked))
			}
			confirm := func(ctx context.Context) error {
				if err := check(ctx, ""); err != nil {
					return err
				}
				now, err := windowsRevisionConfig(ctx, config)
				if err != nil || now != options {
					return errors.Join(ErrStateChanged, err)
				}
				return nil
			}
			input := WindowsRevisionBuildScope{Binding: binding, Target: target, CommonGit: common, LinkedGit: linked,
				Check: check, SourceMaxFileBytes: options.maxFileBytes}
			input.WithGit = func(ctx context.Context, budget int64, use func(WindowsRevisionGit) error) error {
				return o.withWindowsRevisionGit(ctx, binding.Policy, common, req.Revision, budget, confirm, use)
			}
			return scope.publish(ctx, req, confirm, input, build, boundary)
		})
}

func (s windowsRevisionScope) publish(ctx context.Context, req WindowsRevisionRequest, confirm func(context.Context) error,
	input WindowsRevisionBuildScope, build func(WindowsRevisionBuildScope) (index.RevisionManifest, error),
	boundary func(string)) (out WindowsRevisionPublication, resultErr error) {
	if err := confirm(ctx); err != nil {
		return out, err
	}
	profile, err := s.profileFolder(ctx, true)
	if err != nil {
		return out, err
	}
	defer func() { resultErr = errors.Join(resultErr, profile.control.Close()) }()
	active, expected, err := profile.readRevisionHead(ctx, req.Profile)
	if err != nil {
		return out, err
	}
	activeBinding := ""
	if expected != "" && s.matches(active) {
		activeBinding = active.Binding
	}
	next := s.headFor(req.Revision)
	job, err := windowsRevisionFolder(ctx, profile, "job-"+next.Binding, profile.acl, expected == "" || active.Binding != next.Binding)
	if err != nil {
		return out, err
	}
	defer func() { resultErr = errors.Join(resultErr, job.control.Close()) }()
	draft, seen, err := job.readRevisionRecord(ctx, windowsRevisionDraftName, req.Profile)
	if err != nil {
		return out, err
	}
	if seen == "" {
		if active.Binding == next.Binding {
			return out, ErrStoreRecoveryRequired
		}
		if existing, err := job.control.OpenDirectory("data"); err == nil {
			return out, errors.Join(ErrStoreRecoveryRequired, existing.Close())
		} else if !errors.Is(err, os.ErrNotExist) {
			return out, err
		}
		next.ParentBinding = activeBinding
		raw, err := json.Marshal(next)
		if err != nil {
			return out, err
		}
		if err := job.publishStagedWorktreeFile(ctx, windowsRevisionDraftName, raw); err != nil {
			return out, err
		}
	} else {
		next.ParentBinding = draft.ParentBinding
		if draft != next {
			return out, ErrStoreRecoveryRequired
		}
	}
	sealed, receipt, err := job.readRevisionRecord(ctx, windowsRevisionSealName, req.Profile)
	if err != nil {
		return out, err
	}
	if active.Binding == next.Binding && (receipt == "" || active != sealed) {
		return out, ErrStoreRecoveryRequired
	}
	if receipt != "" && (!s.matches(sealed) || next.Binding != sealed.Binding || next.ParentBinding != sealed.ParentBinding) {
		return out, ErrStoreRecoveryRequired
	}
	if next.Binding != activeBinding && next.ParentBinding != activeBinding {
		// Selecting a previously active sealed revision deliberately may
		// switch the head. An unfinished job cannot adopt a newer head.
		wasActive, observed, err := job.readRevisionRecord(ctx, windowsRevisionPublishedName, req.Profile)
		if err != nil || observed != "" && wasActive != sealed {
			return out, errors.Join(ErrStoreRecoveryRequired, err)
		}
		if receipt == "" || observed == "" {
			return out, ErrRevisionDraftSuperseded
		}
	}
	acl := windowsControlACL{owner: job.acl.owner, inheritOwner: true}
	data, err := windowsRevisionFolder(ctx, job, "data", acl, receipt == "")
	if err != nil {
		return out, err
	}
	defer func() { resultErr = errors.Join(resultErr, data.control.Close()) }()
	if receipt == "" {
		input.Digest = next.Binding
		// The enclosing worktree writer checks full authority at each batch
		// and at publication. Historical rows bind to that same held scope.
		priorCheck := revisionHistoricalCheck(input.Check)
		origins := windowsRevisionOrigins{scope: s, profile: profile, check: priorCheck}
		defer func() { resultErr = errors.Join(resultErr, origins.close()) }()
		input.ResolveOrigin = origins.use
		if next.ParentBinding != "" {
			var parent *windowsSealedRevision
			defer func() {
				if parent != nil {
					resultErr = errors.Join(resultErr, parent.close())
				}
			}()
			input.PreviousOID = active.Revision
			input.OpenPrevious = func(ctx context.Context) (*index.RevisionStage, error) {
				if parent == nil {
					var err error
					parent, _, err = s.openRevisionByBinding(ctx, profile, next.ParentBinding, priorCheck)
					if err != nil {
						return nil, err
					}
				}
				return parent.RevisionStage, nil
			}
		}
		next, err = buildWindowsRevisionDraft(ctx, data, next, req.MaxDatabaseBytes, input, build)
		if err != nil {
			return out, err
		}
	} else {
		next = sealed
	}
	verified, err := openWindowsSealedRevisionDatabase(ctx, data.control, next.proof(), data.acl.check, input.Check)
	if err != nil {
		return out, err
	}
	defer func() { resultErr = errors.Join(resultErr, verified.close()) }()
	checkpoint, err := verified.Checkpoint(ctx)
	if err != nil || checkpoint.CompletedFiles != next.Manifest.Entries {
		return out, errors.Join(ErrStoreRecoveryRequired, err)
	}
	if err := confirm(ctx); err != nil {
		return out, err
	}
	if receipt == "" {
		raw, err := json.Marshal(next)
		if err != nil {
			return out, err
		}
		if err := job.publishStagedWorktreeFile(ctx, windowsRevisionSealName, raw); err != nil {
			return out, err
		}
	}
	reused := active == next
	if !reused {
		if activeBinding != "" {
			if err := markPreviousRevisionPublished(ctx, profile, active); err != nil {
				return out, err
			}
		}
		if err := profile.writeRevisionHead(ctx, expected, next, confirm, boundary); err != nil {
			return out, err
		}
	}
	return WindowsRevisionPublication{Job: next.Binding, Revision: next.Revision, Generation: next.Generation, Manifest: next.Manifest, Reused: reused}, nil
}

// Record historical eligibility only while the authenticated active head
// proves this revision really won the publication switch.
func markPreviousRevisionPublished(ctx context.Context, profile windowsMaintenanceFiles, active windowsRevisionHead) (resultErr error) {
	job, err := windowsRevisionFolder(ctx, profile, "job-"+active.Binding, profile.acl, false)
	if err != nil {
		return errors.Join(ErrStoreRecoveryRequired, err)
	}
	defer func() { resultErr = errors.Join(resultErr, job.control.Close()) }()
	sealed, _, err := job.readRevisionRecord(ctx, windowsRevisionSealName, active.Profile)
	if err != nil || sealed != active {
		return errors.Join(ErrStoreRecoveryRequired, err)
	}
	head, observed, err := job.readRevisionRecord(ctx, windowsRevisionPublishedName, active.Profile)
	if err != nil || observed != "" && head != active {
		return errors.Join(ErrStoreRecoveryRequired, err)
	}
	if observed != "" {
		return nil
	}
	raw, err := json.Marshal(active)
	if err != nil {
		return err
	}
	return job.publishStagedWorktreeFile(ctx, windowsRevisionPublishedName, raw)
}

func (h windowsRevisionHead) proof() windowsRevisionDatabaseProof {
	return windowsRevisionDatabaseProof{binding: h.Binding, size: h.DatabaseSize, root: h.ProofRoot}
}

// ReadWindowsPublishedRevision pins one authenticated generation while the
// trusted callback assembles its response. Deliver buffered responses only
// after a successful return. The callback must not retain the stage.
func ReadWindowsPublishedRevision(ctx context.Context, installation, worktree, profile string,
	use func(WindowsRevisionPublication, *index.RevisionStage) error) (out WindowsRevisionReadVolume, resultErr error) {
	if use == nil {
		return out, ErrProfileInput
	}
	pools, err := openWindowsScopedPools(ctx, installation, worktree, profile, false)
	if err != nil {
		return out, err
	}
	defer func() { resultErr = errors.Join(resultErr, pools.Close()) }()
	options, err := windowsRevisionConfig(ctx, pools.config)
	if err != nil {
		return out, err
	}
	s := windowsRevisionScope{pools.worktree, pools.binding, pools.Summary.IndexIncarnation, options.digest}
	folder, err := s.profileFolder(ctx, false)
	if errors.Is(err, os.ErrNotExist) {
		return out, ErrRevisionNotPublished
	}
	if err != nil {
		return out, err
	}
	defer func() { resultErr = errors.Join(resultErr, folder.control.Close()) }()
	head, expected, err := folder.readRevisionHead(ctx, profile)
	if err != nil {
		return out, err
	}
	if expected == "" {
		return out, ErrRevisionNotPublished
	}
	if !s.matches(head) {
		return out, errors.Join(ErrProfileDenied, ErrRevisionStale)
	}
	job, err := windowsRevisionFolder(ctx, folder, "job-"+head.Binding, folder.acl, false)
	if err != nil {
		return out, errors.Join(ErrStoreRecoveryRequired, err)
	}
	defer func() { resultErr = errors.Join(resultErr, job.control.Close()) }()
	sealed, receipt, err := job.readRevisionRecord(ctx, windowsRevisionSealName, profile)
	if err != nil || receipt == "" || sealed != head {
		return out, errors.Join(ErrStoreRecoveryRequired, err)
	}
	data, err := windowsRevisionFolder(ctx, job, "data", windowsControlACL{owner: job.acl.owner, inheritOwner: true}, false)
	if err != nil {
		return out, errors.Join(ErrStoreRecoveryRequired, err)
	}
	defer func() { resultErr = errors.Join(resultErr, data.control.Close()) }()
	check := func(ctx context.Context, name string) error {
		if name != "" {
			return errors.Join(ctx.Err(), policy.CheckConfiguredPath(name, s.Binding.Policy.DeniedGlobs))
		}
		if err := pools.CheckObservationBinding(ctx); err != nil {
			return err
		}
		now, err := windowsRevisionConfig(ctx, pools.config)
		if err != nil || now != options {
			return errors.Join(ErrStateChanged, err)
		}
		return nil
	}
	verified, err := openWindowsSealedRevisionDatabase(ctx, data.control, head.proof(), data.acl.check, check)
	if err != nil {
		return out, err
	}
	defer func() { resultErr = errors.Join(resultErr, verified.close()) }()
	origins := windowsRevisionOrigins{scope: s, profile: folder, check: revisionHistoricalCheck(check)}
	defer func() { resultErr = errors.Join(resultErr, origins.close()) }()
	verified.SetRevisionOriginReader(origins.use)
	record, err := pools.openRevisionRecords(ctx)
	if err != nil {
		return out, err
	}
	member := model.ScopeMember{WorktreeID: head.Worktree, ProfileID: head.Profile, GenerationID: head.Generation,
		SnapshotDigest: head.Manifest.Digest, PolicyDigest: head.Policy, PolicyEpoch: head.PolicyEpoch, BindingRevision: head.BindingRevision,
		IndexIncarnation: head.IndexIncarnation, RecordsIncarnation: record.Identity.Incarnation, RecordEpoch: record.RecordEpoch}
	vector := model.ScopeVector{Kind: "single", Members: []model.ScopeMember{member}, CatalogIncarnation: head.CatalogIncarnation, UnavailableMembers: []model.MemberUnavailable{}}
	vector.VectorDigest, err = model.ComputeScopeVectorDigest(vector, 32768)
	if err != nil {
		return out, err
	}
	publication := WindowsRevisionPublication{Job: head.Binding, Revision: head.Revision, Generation: head.Generation, Manifest: head.Manifest,
		Scope: vector, MaxOutputBytes: s.Binding.Policy.MaxOutputBytes}
	if err := use(publication, verified.RevisionStage); err != nil {
		return out, err
	}
	if err := check(ctx, ""); err != nil {
		return out, err
	}
	volume := origins.volume()
	volume.DatabaseBytes += verified.disk.dataBytes
	volume.ProofBytes += verified.disk.proofBytes
	return volume, pools.Check(ctx)
}

func (p *WindowsScopedPools) openRevisionRecords(ctx context.Context) (records.State, error) {
	db, err := p.openWorktreePool(ctx, p.worktree, "records", p.Summary.RecordsIncarnation, p.worktreeLease)
	if err != nil {
		return records.State{}, err
	}
	store, err := records.OpenAuthenticatedImage(ctx, db, p.worktree.scope, p.worktreeLease)
	if err != nil {
		return records.State{}, err
	}
	return store.ReadState(ctx, 100000, func(ctx context.Context, id records.Identity) error {
		if id.Incarnation != p.Summary.RecordsIncarnation || id.WorktreeID != p.worktree.scope {
			return ErrProfileDenied
		}
		return p.CheckObservationBinding(ctx)
	})
}

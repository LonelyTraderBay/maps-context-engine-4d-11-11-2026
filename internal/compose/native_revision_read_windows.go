package compose

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"time"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/app"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/contextpack"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/model"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/store/sqlite"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/store/sqlite/index"
)

type windowsRevisionReads struct {
	installation, worktree, profile string
	principal                       app.CorePrincipal
	pools                           *sqlite.WindowsScopedPools
	cursor                          *contextpack.CursorCodec
}

func openWindowsRevisionReads(ctx context.Context, installation, selected, worktree, profile string, cpus int) (_ *windowsRevisionReads, _ *app.RuntimeConfigService, resultErr error) {
	if selected != "" && selected != filepath.Join(installation, "runtime.json") {
		return nil, nil, sqlite.ErrProfileDenied
	}
	startup, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	_, err := sqlite.ReadWindowsPublishedRevision(startup, installation, worktree, profile,
		func(sqlite.WindowsRevisionPublication, *index.RevisionStage) error { return nil })
	if err != nil {
		return nil, nil, err
	}
	pools, err := sqlite.OpenWindowsRevisionAuthority(startup, installation, worktree, profile)
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(resultErr, pools.Close())
		}
	}()
	config, err := app.NewRuntimeConfigService(startup, windowsInspectionConfig{pools: pools}, cpus)
	if err != nil {
		return nil, nil, err
	}
	key, err := pools.CursorKey(startup)
	if err != nil {
		return nil, nil, err
	}
	defer clear(key[:])
	codec, err := contextpack.NewCursorCodec(key)
	if err != nil {
		return nil, nil, err
	}
	id := "installation:" + pools.Summary.InstallationID
	b := &windowsRevisionReads{installation: installation, worktree: worktree, profile: profile, pools: pools, cursor: codec,
		principal: app.CorePrincipal{ID: id, Digest: revisionReadDigest("MCE4D-OS-PRINCIPAL1\x00" + id),
			BindingDigest: revisionReadDigest("MCE4D-BINDING1\x00" + id + "\x00" + worktree + "\x00" + profile)}}
	return b, config, nil
}

func revisionReadDigest(value string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(value))) }

func (b *windowsRevisionReads) Authenticate(ctx context.Context) (app.CorePrincipal, error) {
	return b.principal, b.pools.CheckObservationBinding(ctx)
}

func (b *windowsRevisionReads) AuthorizeRequest(ctx context.Context, p app.CorePrincipal, _ string, request model.Request) error {
	if p != b.principal {
		return ErrAuthority
	}
	var scope *model.ScopeRequest
	switch r := request.(type) {
	case model.StatusRequest:
		scope = r.Scope
	case model.LocateRequest:
		scope = r.Scope
	case model.GraphQueryRequest:
		scope = r.Scope
	}
	if scope != nil && (scope.GroupID != nil || scope.WorktreeID != nil && *scope.WorktreeID != b.worktree ||
		scope.ProfileID != nil && *scope.ProfileID != b.profile) {
		return ErrAuthority
	}
	return b.pools.CheckObservationBinding(ctx)
}

func (b *windowsRevisionReads) AuthorizeResponse(ctx context.Context, p app.CorePrincipal, _ string, _ model.Request, response model.Response) error {
	if p != b.principal || response.Scope == nil {
		return ErrAuthority
	}
	return b.withRevision(ctx, func(published sqlite.WindowsRevisionPublication, _ *index.RevisionStage) error {
		return model.ComparePinnedScope(*response.Scope, published.Scope, 32768)
	})
}

func (b *windowsRevisionReads) withRevision(ctx context.Context, use func(sqlite.WindowsRevisionPublication, *index.RevisionStage) error) error {
	_, err := sqlite.ReadWindowsPublishedRevision(ctx, b.installation, b.worktree, b.profile, use)
	switch {
	case errors.Is(err, sqlite.ErrStoreRecoveryRequired):
		return app.ErrCoreStoreRecovery
	case errors.Is(err, sqlite.ErrRevisionStale), errors.Is(err, sqlite.ErrRevisionNotPublished):
		return contextpack.ErrCursorExpired
	default:
		return err
	}
}

func revisionReadScope(requested *model.ScopeRequest, published sqlite.WindowsRevisionPublication) error {
	if requested == nil {
		return nil
	}
	if requested.GenerationID != nil && *requested.GenerationID != published.Generation {
		return contextpack.ErrCursorExpired
	}
	if requested.PinnedVector != nil && model.ComparePinnedScope(*requested.PinnedVector, published.Scope, 32768) != nil {
		return contextpack.ErrCursorExpired
	}
	return nil
}

func revisionReadResponse(options app.CoreCallOptions, published sqlite.WindowsRevisionPublication) model.Response {
	options.MaxOutputBytes = min(options.MaxOutputBytes, published.MaxOutputBytes)
	response := baseResponse(options, published.Scope)
	response.Status = "partial"
	response.Coverage = model.Coverage{Status: "partial",
		ScopeDescription: fmt.Sprintf("Git revision %s. %d admitted text files and %d source bytes.", published.Revision, published.Manifest.SourceFiles, published.Manifest.SourceBytes),
		Capabilities:     []model.Capability{{Name: "text_search", ProviderID: "mce4d_revision_text", ProviderVersion: "1", Status: "supported_scope_complete"}},
		Gaps:             []model.Gap{{Code: "SEMANTIC_INDEX_UNAVAILABLE", Reason: "This revision contains verified source text and no semantic facts.", SourceRefs: []model.SourceRef{}}}}
	missed := published.Manifest.Entries - published.Manifest.SourceFiles
	if missed > 0 {
		response.Coverage.Gaps = append(response.Coverage.Gaps, model.Gap{Code: "SOURCE_EXCLUSIONS",
			Reason: "Some catalog entries have no admitted text.", Count: &missed, SourceRefs: []model.SourceRef{}})
	}
	return response
}

func (b *windowsRevisionReads) WorkspaceStatus(ctx context.Context, p app.CorePrincipal, request model.StatusRequest, options app.CoreCallOptions) (blocks [][]byte, err error) {
	err = b.withRevision(ctx, func(publication sqlite.WindowsRevisionPublication, _ *index.RevisionStage) error {
		if err := revisionReadScope(request.Scope, publication); err != nil {
			return err
		}
		response := revisionReadResponse(options, publication)
		if request.Verify != nil && *request.Verify == "workspace" {
			response.Freshness.Status = "unknown"
		}
		response.Data = b.revisionStatusData(publication, response.Coverage.Capabilities)
		blocks, err = encodeResponse(response)
		return err
	})
	return blocks, err
}

func (b *windowsRevisionReads) Locate(ctx context.Context, p app.CorePrincipal, request model.LocateRequest, options app.CoreCallOptions) (blocks [][]byte, err error) {
	if request.RelationFocus != "" || request.Query == nil || request.Position != nil || request.Package != nil || len(request.Kinds) != 0 || request.Path != nil {
		return nil, app.ErrCoreUnsupported
	}
	err = b.withRevision(ctx, func(publication sqlite.WindowsRevisionPublication, stage *index.RevisionStage) error {
		if err := revisionReadScope(request.Scope, publication); err != nil {
			return err
		}
		response := revisionReadResponse(options, publication)
		response.Data = model.LocateData{Operation: "locate", Candidates: []model.Candidate{}}
		if request.Mode != "text" {
			if request.Cursor != nil {
				return contextpack.ErrCursorInvalid
			}
			blocks, err = encodeResponse(response)
			return err
		}
		wanted := request
		wanted.Cursor = nil
		raw, e := json.Marshal(wanted)
		if e != nil {
			return e
		}
		binding := contextpack.CursorBinding{Purpose: "list", PrincipalDigest: p.Digest, BindingDigest: p.BindingDigest,
			RequestDigest: revisionReadDigest(string(raw)), OrderVersion: "revision-text-v1", Scope: publication.Scope,
			ResultID: publication.Generation, ResultDigest: publication.Manifest.Digest}
		guard := func(ctx context.Context, verified contextpack.CursorBinding) error {
			if model.ComparePinnedScope(verified.Scope, publication.Scope, 32768) != nil {
				return contextpack.ErrCursorExpired
			}
			return b.pools.CheckObservationBinding(ctx)
		}
		input := index.RevisionTextRequest{Query: *request.Query, MaxChunks: 256}
		if request.Cursor != nil {
			claims, e := b.cursor.VerifyPrincipal(ctx, *request.Cursor, "list", p.Digest, guard)
			if e != nil {
				return e
			}
			if claims.Binding.RequestDigest != binding.RequestDigest || claims.Binding.BindingDigest != binding.BindingDigest ||
				claims.Binding.OrderVersion != binding.OrderVersion || len(claims.Position.LastKey) != 0 {
				return contextpack.ErrCursorInvalid
			}
			position, e := stage.RevisionTextPosition(ctx, claims.Position.NextItem, claims.Position.NextByteOffset)
			if e != nil {
				return e
			}
			input.After = &position
		}
		for limit := request.Limit; limit >= 1; limit /= 2 {
			input.Limit = int(limit)
			page, e := stage.SearchRevisionText(ctx, input)
			if e != nil {
				return e
			}
			data := model.LocateData{Operation: "locate", Candidates: make([]model.Candidate, 0, len(page.Hits))}
			for _, hit := range page.Hits {
				identity := model.GraphIdentity{WorktreeID: b.worktree, ProfileID: b.profile, GenerationID: publication.Generation}
				ref := model.SourceRef{WorktreeID: b.worktree, ProfileID: b.profile, GenerationID: publication.Generation, Path: hit.Path,
					ContentHash: hit.SHA256, Range: model.ByteRange{StartByte: hit.Start, EndByte: hit.End}}
				hash := hit.SHA256
				data.Candidates = append(data.Candidates, model.Candidate{Ref: &model.FileRef{Kind: "file", GraphIdentity: identity, Path: hit.Path, ContentHash: &hash},
					Name: path.Base(hit.Path), QualifiedName: hit.Path, SourceRefs: []model.SourceRef{ref}, EvidenceRefs: []model.EvidenceRef{}})
			}
			response.Pagination = baseResponse(options, publication.Scope).Pagination
			response.Data = data
			response.Pagination.ReturnedCount = int64(len(data.Candidates))
			if page.Next != nil {
				next, e := b.cursor.Issue(ctx, binding, contextpack.SignedPosition{LastKey: []string{}, NextItem: page.Next.Entry, NextByteOffset: page.Next.End}, guard)
				if e != nil {
					return e
				}
				reason := "limit"
				if page.BudgetReached {
					reason = "read_budget"
				}
				response.Pagination.Truncated = true
				response.Pagination.EnumerationComplete = false
				response.Pagination.NextCursor = &next
				response.Pagination.LimitReason = &reason
				response.Pagination.OptionalPending = nil
			}
			blocks, e = encodeResponse(response)
			if e == nil {
				return nil
			}
		}
		return contextpack.ErrItemTooLarge
	})
	return blocks, err
}

func (*windowsRevisionReads) ContextPack(context.Context, app.CorePrincipal, model.PackRequest, app.CoreCallOptions) ([][]byte, error) {
	return nil, app.ErrCoreUnsupported
}
func (*windowsRevisionReads) ExpandPack(context.Context, app.CorePrincipal, model.ExpandRequest, app.CoreCallOptions) ([][]byte, error) {
	return nil, app.ErrCoreUnsupported
}
func (*windowsRevisionReads) ValidatePack(context.Context, app.CorePrincipal, model.ValidateRequest, app.CoreCallOptions) ([][]byte, error) {
	return nil, app.ErrCoreUnsupported
}
func (*windowsRevisionReads) RenamePreview(context.Context, app.CorePrincipal, model.Request, app.CoreCallOptions) ([][]byte, error) {
	return nil, app.ErrCoreUnsupported
}
func (b *windowsRevisionReads) VerifyDelivery(ctx context.Context, p app.CorePrincipal, _ string, _ model.Request, _ model.Response) error {
	if p != b.principal {
		return ErrAuthority
	}
	return b.pools.CheckObservationBinding(ctx)
}

func (b *windowsRevisionReads) revisionStatusData(publication sqlite.WindowsRevisionPublication, capabilities []model.Capability) model.StatusData {
	return model.StatusData{Operation: "status", Scopes: publication.Scope.Members, Capabilities: capabilities, ProjectStage: "implemented_scope",
		IndexState: "published", RegisteredScopes: []model.RegisteredScopeStatus{{WorktreeID: b.worktree, ProfileID: &b.profile, RootStatus: "registered", IndexState: "published"}}}
}

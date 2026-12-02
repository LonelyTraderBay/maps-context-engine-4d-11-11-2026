package compose

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/app"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/catalog"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/model"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/policy"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/ports"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/search"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/snapshot"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/store/sqlite/index"
)

func TestLocateRelationRootsKeepAmbiguityAndRequirePublishedGoSymbol(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	backend, request, scope := publishLocateRootsFixture(t, ctx)
	options := app.CoreCallOptions{RequestID: "11111111-1111-4111-8111-111111111111", MaxOutputBytes: 24576, DeliveryMode: "mcp_dual"}
	hasGap := func(gaps []model.Gap, code string) bool {
		return slices.ContainsFunc(gaps, func(gap model.Gap) bool { return gap.Code == code })
	}
	locate := func(t *testing.T, lookup model.LocateRequest) (model.LocateData, model.Coverage) {
		t.Helper()
		blocks, err := backend.locateEvidence(ctx, app.CorePrincipal{}, lookup, options, scope, request)
		if err != nil || len(blocks) != 2 {
			t.Fatalf("expected a locate response: %d blocks, %v", len(blocks), err)
		}
		var envelope struct {
			Coverage model.Coverage
			Data     json.RawMessage
		}
		if err := json.Unmarshal(blocks[0], &envelope); err != nil {
			t.Fatal(err)
		}
		data, err := model.DecodeLocateDataJSON(envelope.Data, 24576)
		if err != nil {
			t.Fatal(err)
		}
		return data, envelope.Coverage
	}
	t.Run("same name and qualified lookup", func(t *testing.T) {
		request := request
		request.Mode, request.Query = "exact", "Probe"
		result, err := backend.searchLocateEvidenceSymbols(ctx, request, true)
		if err != nil || len(result.Symbols) != 3 || !result.Truncated || !result.Ambiguous {
			t.Fatalf("expected three candidates and visible ambiguity: %+v, %v", result, err)
		}
		data, coverage := locate(t, model.LocateRequest{Mode: "evidence", Query: &request.Query, Limit: 10, RelationFocus: "dependencies"})
		if len(data.Candidates) != 3 || len(data.Relations) != 0 || !hasGap(coverage.Gaps, "LOCATE_RELATION_AMBIGUOUS") {
			t.Fatalf("missing ambiguity marker: %+v, %+v", data, coverage)
		}
		request.Path = "unique.go"
		result, err = backend.searchLocateEvidenceSymbols(ctx, request, true)
		if err != nil || result.Ambiguous || len(result.Symbols) != 1 || result.Symbols[0].Source.Path != request.Path {
			t.Fatalf("a file filter did not disambiguate: %+v, %v", result, err)
		}
		request.Path, request.Query = "", "unique.Probe"
		result, err = backend.searchLocateEvidenceSymbols(ctx, request, true)
		if err != nil || result.Ambiguous || len(result.Symbols) != 1 || result.Symbols[0].Symbol.QualifiedName != request.Query {
			t.Fatalf("qualified lookup did not disambiguate: %+v, %v", result, err)
		}
		legacy, err := backend.searchLocateEvidenceSymbols(ctx, request, false)
		if err != nil || len(legacy.Symbols) != 0 {
			t.Fatalf("qualified opt-in changed legacy lookup: %+v, %v", legacy, err)
		}
	})
	t.Run("literal route precedes Go source ranking", func(t *testing.T) {
		question := "Where is the magic probe value used on /orders?"
		data, coverage := locate(t, model.LocateRequest{Mode: "evidence", Match: "question", Query: &question, Limit: 3, RelationFocus: "dependencies"})
		if len(data.Candidates) != 1 || data.Candidates[0].QualifiedName != "routes.ts#OrderScreen" ||
			hasGap(coverage.Gaps, "GO_QUESTION_CANDIDATES") || hasGap(coverage.Gaps, "LEXICAL_CANDIDATES") {
			t.Fatalf("literal route lost priority: %+v, %+v", data, coverage)
		}
	})
	t.Run("Go position and snippet fallback", func(t *testing.T) {
		for _, tc := range []struct {
			path, refKind string
			unproven      bool
		}{
			{"unique.go", "symbol", false},
			{"short.go", "file", true},
			{"overlap.go", "file", true},
			{"unindexed.go", "file", true},
		} {
			t.Run(tc.path, func(t *testing.T) {
				request := request
				request.Path, request.Query = tc.path, "Where is the magic probe value used?"
				blocks, err := backend.locateGoQuestion(ctx, options, scope, request, "dependencies")
				if err != nil || len(blocks) != 2 {
					t.Fatalf("expected a question response: %d blocks, %v", len(blocks), err)
				}
				var got struct {
					Coverage model.Coverage
					Data     struct {
						Candidates []struct {
							Ref struct{ Kind string }
						}
						Excerpts  []model.LocatedExcerpt
						Relations []model.LocateRelation
					}
				}
				if err := json.Unmarshal(blocks[0], &got); err != nil {
					t.Fatal(err)
				}
				if len(got.Data.Candidates) != 1 || got.Data.Candidates[0].Ref.Kind != tc.refKind ||
					len(got.Data.Excerpts) != 1 || got.Data.Excerpts[0].SourceRef.Path != tc.path ||
					!strings.Contains(got.Data.Excerpts[0].Content, "func Probe()") ||
					hasGap(got.Coverage.Gaps, "LOCATE_RELATION_UNPROVEN") != tc.unproven || len(got.Data.Relations) != 0 {
					t.Fatalf("unexpected Go root or fallback snippet: %s", blocks[0])
				}
			})
		}
	})
	t.Run("Go position rejects stale source", func(t *testing.T) {
		file, err := backend.Reader.Index.ReadPublishedFile(ctx, index.PublishedFileRequest{
			ProfileID: request.ProfileID, GenerationID: request.GenerationID, Path: "unique.go",
			AuthorizeGeneration: request.AuthorizeGeneration, AuthorizePath: request.AuthorizePath,
			Scanner: request.Scanner, MaxManifestBytes: request.MaxManifestBytes, MaxFileBytes: request.MaxFileBytes,
		})
		if err != nil {
			t.Fatal(err)
		}
		const fileStart = int64(len("package fixture\n"))
		section := search.GoQuestionSection{Path: file.Path, Range: model.ByteRange{StartByte: fileStart, EndByte: int64(len(file.Bytes)) - 1}}
		staleGeneration := file
		staleGeneration.GenerationID = "66666666-6666-4666-8666-666666666666"
		if _, ok, err := backend.resolveGoQuestionSymbol(ctx, request, section, staleGeneration); ok || !errors.Is(err, ErrScopeChanged) {
			t.Fatalf("stale generation resolved: %t, %v", ok, err)
		}
		file.ContentHash = strings.Repeat("f", 64)
		if _, ok, err := backend.resolveGoQuestionSymbol(ctx, request, section, file); ok || !errors.Is(err, index.ErrCaptureMismatch) {
			t.Fatalf("wrong source hash resolved: %t, %v", ok, err)
		}
	})
}

type locateRootsTestLease struct{}

func (locateRootsTestLease) Check(ctx context.Context, _ string, _ ports.LeaseMode) error {
	return ctx.Err()
}
func (locateRootsTestLease) CheckWriter(ctx context.Context, _, _ string) error { return ctx.Err() }
func (l locateRootsTestLease) HoldWriter(ctx context.Context, _, _ string) (ports.LeaseGuard, error) {
	return l, ctx.Err()
}
func (l locateRootsTestLease) HoldIndexStream(ctx context.Context, _, _ string) (ports.LeaseGuard, error) {
	return l, ctx.Err()
}
func (locateRootsTestLease) Close() error { return nil }

func publishLocateRootsFixture(t *testing.T, ctx context.Context) (*CoreBackend, search.Request, ScopeObservation) {
	t.Helper()
	const worktree, generation, job = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222", "33333333-3333-4333-8333-333333333333"
	const source = "package fixture\nfunc Probe() string { return \"magic probe value\" }\n"
	const start = int64(len("package fixture\n"))
	const maxBytes = 8192
	path := filepath.Join(t.TempDir(), "index.sqlite")
	slashPath := filepath.ToSlash(path)
	if filepath.VolumeName(path) != "" {
		slashPath = "/" + slashPath
	}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: slashPath}).String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	lease := locateRootsTestLease{}
	identity, err := index.Initialize(ctx, db, worktree, lease)
	if err != nil {
		t.Fatal(err)
	}
	store, err := index.Open(ctx, db, db, worktree, lease)
	if err != nil {
		t.Fatal(err)
	}
	profile, digest := strings.Repeat("a", 64), strings.Repeat("b", 64)
	manifest := model.CaptureManifest{SchemaVersion: 1, WorktreeID: worktree, ProfileID: profile, PolicyDigest: digest,
		ProviderDigest: strings.Repeat("c", 64), DependencyInputDigests: []string{}}
	var files []snapshot.File
	var classes []index.FileClassification
	var symbols []model.SymbolFact
	var relations []model.RelationFact
	for _, path := range []string{"overlap.go", "routes.ts", "short.go", "unindexed.go", "unique.go"} {
		body, kind := source, "go"
		if path == "routes.ts" {
			body, kind = "/orders OrderScreen", "typescript"
		}
		file, err := snapshot.NewFile(path, []byte(body), maxBytes)
		if err != nil {
			t.Fatal(err)
		}
		hash, length := file.ContentHash(), int64(file.Len())
		files = append(files, file)
		classes = append(classes, index.FileClassification{Path: path, Kind: kind})
		manifest.Files = append(manifest.Files, model.ManifestFile{Path: path, Status: "captured", ContentHash: &hash, ByteLength: &length})
		addSymbol := func(suffix string, end int64) {
			packageKey := "fixture"
			symbols = append(symbols, model.SymbolFact{SymbolID: path + suffix, Path: &path, PackageKey: &packageKey,
				Kind: "function", Name: "Probe", QualifiedName: strings.TrimSuffix(path, ".go") + ".Probe", ScopeKey: packageKey,
				Range: &model.ByteRange{StartByte: start, EndByte: end}})
		}
		switch path {
		case "overlap.go":
			addSymbol("-one", length-1)
			addSymbol("-two", length)
		case "routes.ts":
			routeSpan := model.ByteRange{StartByte: 0, EndByte: 7}
			componentSpan := model.ByteRange{StartByte: 8, EndByte: length}
			componentID := "order-screen"
			symbols = append(symbols, model.SymbolFact{SymbolID: "orders-route", Path: &path, Range: &routeSpan,
				Kind: "route", Name: "/orders", QualifiedName: "routes.ts#/orders", ScopeKey: "routes"},
				model.SymbolFact{SymbolID: componentID, Path: &path, Range: &componentSpan,
					Kind: "function", Name: "OrderScreen", QualifiedName: "routes.ts#OrderScreen", ScopeKey: "routes"})
			relations = append(relations, model.RelationFact{RelationID: "route-component", SourceSymbolID: "orders-route", TargetSymbolID: &componentID,
				Kind: "ROUTE_COMPONENT", EvidenceKind: "type_resolved", SitePath: path, Range: componentSpan})
		case "short.go":
			addSymbol("-short", start+int64(len("func Probe")))
		case "unique.go":
			addSymbol("-full", length-1)
			addSymbol("-fragment", start+4)
			symbols[len(symbols)-1].Name, symbols[len(symbols)-1].QualifiedName = "Fragment", "unique.Fragment"
		}
	}
	captured, err := snapshot.Freeze(manifest, files, maxBytes, maxBytes)
	if err != nil {
		t.Fatal(err)
	}
	scanner, err := policy.NewScanner(maxBytes)
	if err != nil {
		t.Fatal(err)
	}
	authorize := func(ctx context.Context, _, _, _ string, _ int64) error { return ctx.Err() }
	begin := index.BeginGenerationRequest{GenerationID: generation, JobID: job, PolicyEpoch: 1, Snapshot: captured,
		Writer: lease, Authorize: authorize, MaxManifestBytes: maxBytes}
	if err := store.BeginGeneration(ctx, begin); err != nil {
		t.Fatal(err)
	}
	capture := index.CaptureWrite{GenerationID: generation, JobID: job, PolicyEpoch: 1, Snapshot: captured,
		Writer: lease, Authorize: authorize, Scanner: scanner, MaxManifestBytes: maxBytes, MaxSourceBytes: maxBytes}
	if err := store.StageFiles(ctx, index.StageFilesRequest{Capture: capture, Files: classes}); err != nil {
		t.Fatal(err)
	}
	stream, err := store.BeginProviderStage(ctx, capture, authorize)
	if err != nil {
		t.Fatal(err)
	}
	snapshotDigest := captured.Manifest().SnapshotDigest
	batch := model.ProviderBatch{ProviderProtocol: 1, Type: "analyze_batch", JobID: job, Sequence: 1,
		Packages: []model.PackageFact{{PackageKey: "fixture", ImportPath: "example.invalid/fixture", ModuleKey: "fixture", Variant: "production", InputDigest: snapshotDigest, SemanticStatus: "partial"}},
		Symbols:  symbols, Relations: relations, Diagnostics: []model.DiagnosticFact{}}
	stream, err = store.StageProviderBatch(ctx, index.StageProviderRequest{Capture: capture, Stream: stream, Batch: batch, MaxFrameBytes: 65536})
	if err != nil {
		t.Fatal(err)
	}
	done := model.ProviderDone{ProviderProtocol: 1, Type: "analyze_done", JobID: job, Sequence: 2, Status: "partial", InputDigest: snapshotDigest,
		Capabilities: []model.Capability{{Name: "go_semantics", ProviderID: "fixture", ProviderVersion: "1", Status: "partial"}},
		Gaps:         []model.Gap{{Code: "FIXTURE_PARTIAL", Reason: "Fixture coverage is partial.", SourceRefs: []model.SourceRef{}}}}
	if err := store.SealProviderStage(ctx, index.SealProviderRequest{Capture: capture, Stream: stream, Done: done, AuthorizeGeneration: authorize, MaxFrameBytes: 65536}); err != nil {
		t.Fatal(err)
	}
	if err := store.PublishProvider(ctx, index.PublishProviderRequest{Capture: capture, Stream: stream, AuthorizeGeneration: authorize,
		Revalidate:     func(context.Context, *snapshot.Snapshot) error { return nil },
		VerifyProvider: func(context.Context, *snapshot.Snapshot, model.ProviderDone) error { return nil }, MaxFacts: 50, MaxFrameBytes: 65536}); err != nil {
		t.Fatalf("publish root fixture: %v", err)
	}
	if err := store.ReleaseProviderStage(ctx, capture, stream, authorize); err != nil {
		t.Fatal(err)
	}
	request := search.Request{ProfileID: profile, GenerationID: generation, Limit: 10, MaxOutputBytes: 65536,
		MaxManifestBytes: maxBytes, MaxFileBytes: maxBytes, Scanner: scanner, AuthorizePath: authorize, AuthorizeGeneration: authorize}
	member := model.ScopeMember{WorktreeID: worktree, ProfileID: profile, GenerationID: generation, IndexIncarnation: identity.Incarnation,
		SnapshotDigest: snapshotDigest, PolicyDigest: digest, PolicyEpoch: 1}
	scope := ScopeObservation{Vector: model.ScopeVector{Members: []model.ScopeMember{member}},
		Binding: catalog.Binding{Policy: model.PolicyConfig{MaxSourceBytes: maxBytes}, Profile: &model.GoProfile{}}}
	authority := &BoundCoreAuthority{AuthorizeBoundPath: func(ctx context.Context, _ app.CorePrincipal, _ model.PolicyConfig, _ string) error {
		return ctx.Err()
	}}
	return &CoreBackend{Reader: &ScopeReader{Index: store}, Authority: authority,
		limits: model.CoreRuntimeLimits{MaxSourceBytesPerSnapshot: maxBytes}}, request, scope
}

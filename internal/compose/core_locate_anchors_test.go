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

	golanganalysis "github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/analysis/golang"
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
		request.Path, request.Query = "", "example.invalid/fixture/unique.Probe"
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
	t.Run("screen path matching precedes generic Go matches", func(t *testing.T) {
		for _, question := range []string{"Màn hình Review Orders cập nhật giá trị magic ở đâu?", "ReviewOrders cập nhật giá trị magic ở đâu?"} {
			lookup := model.LocateRequest{Mode: "evidence", Match: "question", Query: &question, Limit: 3}
			_, coverage := locate(t, lookup)
			if !hasGap(coverage.Gaps, "GO_QUESTION_CANDIDATES") {
				t.Fatalf("fixture needs a competitive Go match: %+v", coverage)
			}
			lookup.RelationFocus = "dependencies"
			data, coverage := locate(t, lookup)
			if len(data.Candidates) != 1 || data.Candidates[0].QualifiedName != "ReviewOrders.tsx#RunScreen" ||
				hasGap(coverage.Gaps, "GO_QUESTION_CANDIDATES") {
				t.Fatalf("a generic Go match hid the screen candidate for %q: %+v, %+v", question, data, coverage)
			}
		}
	})
	t.Run("denied screen hint only falls back to authorized Go", func(t *testing.T) {
		prior := backend.Authority.AuthorizeBoundPath
		t.Cleanup(func() { backend.Authority.AuthorizeBoundPath = prior })
		var denied, goReads int
		backend.Authority.AuthorizeBoundPath = func(ctx context.Context, _ app.CorePrincipal, _ model.PolicyConfig, path string) error {
			if path == "ReviewOrders.tsx" {
				denied++
				return policy.ErrDeniedPath
			}
			if strings.HasSuffix(path, ".go") {
				goReads++
			}
			return ctx.Err()
		}
		question := "Màn hình Review Orders cập nhật giá trị magic ở đâu?"
		lookup := model.LocateRequest{Mode: "evidence", Match: "question", Query: &question, Limit: 3, RelationFocus: "dependencies"}
		blocks, err := backend.locateEvidence(ctx, app.CorePrincipal{}, lookup, options, scope, request)
		if err != nil || len(blocks) != 2 || denied == 0 || goReads == 0 ||
			!strings.Contains(string(blocks[0]), "GO_QUESTION_CANDIDATES") ||
			strings.Contains(string(blocks[0]), "ReviewOrders.tsx") {
			t.Errorf("expected authorized Go source after denied TS hint: %d blocks, %d TS denials, %d Go reads, %v", len(blocks), denied, goReads, err)
		}

		denied, goReads = 0, 0
		question, lookup.Limit = "inspect trên màn hình Review Orders?", 1
		blocks, err = backend.locateEvidence(ctx, app.CorePrincipal{}, lookup, options, scope, request)
		if err != nil || len(blocks) != 2 || denied == 0 || goReads <= 1 ||
			!strings.Contains(string(blocks[0]), "GO_QUESTION_CANDIDATES") ||
			strings.Contains(string(blocks[0]), "ReviewOrders.tsx") {
			t.Errorf("expected authorized Go source after denied lookahead: %d blocks, %d TS denials, %d Go reads, %v", len(blocks), denied, goReads, err)
		}

		denied, goReads = 0, 0
		question, lookup.Limit = "Review Orders quuxrender?", 3
		blocks, err = backend.locateEvidence(ctx, app.CorePrincipal{}, lookup, options, scope, request)
		if len(blocks) != 0 || !errors.Is(err, app.ErrValidationAuthority) || denied == 0 || goReads == 0 {
			t.Errorf("expected original denial with no matching Go section: %d blocks, %d TS denials, %d Go reads, %v", len(blocks), denied, goReads, err)
		}
	})
	t.Run("generation denial cannot fall back to Go", func(t *testing.T) {
		request := request
		calls := 0
		request.AuthorizeGeneration = func(ctx context.Context, _, _, _ string, _ int64) error {
			calls++
			if calls == 1 {
				return ErrAuthority
			}
			return ctx.Err()
		}
		question := "Màn hình Review Orders cập nhật giá trị magic ở đâu?"
		lookup := model.LocateRequest{Mode: "evidence", Match: "question", Query: &question, Limit: 3, RelationFocus: "dependencies"}
		blocks, err := backend.locateEvidence(ctx, app.CorePrincipal{}, lookup, options, scope, request)
		if len(blocks) != 0 || !errors.Is(err, app.ErrValidationAuthority) || calls != 1 {
			t.Fatalf("generation denial enabled fallback: %d blocks after %d checks, %v", len(blocks), calls, err)
		}
	})
	t.Run("Go position and snippet fallback", func(t *testing.T) {
		for _, tc := range []struct {
			path, refKind, phrase string
		}{
			{"unique.go", "symbol", "deep anchor payload"},
			{"method.go", "symbol", "method anchor findings"},
			{"short.go", "file", "magic probe value"},
			{"overlap.go", "file", "magic probe value"},
			{"unindexed.go", "file", "magic probe value"},
			{"constant.go", "file", "unowned crisp fragment"},
		} {
			t.Run(tc.path, func(t *testing.T) {
				request := request
				request.Path, request.Query = tc.path, "Where is the "+tc.phrase+" used?"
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
					!strings.Contains(got.Data.Excerpts[0].Content, tc.phrase) ||
					tc.path == "unique.go" && strings.Contains(got.Data.Excerpts[0].Content, "func Probe()") ||
					!hasGap(got.Coverage.Gaps, "LOCATE_RELATION_UNPROVEN") || len(got.Data.Relations) != 0 {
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
		sections, err := search.NewGoQuestion("Where is the deep anchor payload used?").Sections(ctx,
			[]search.GoQuestionFile{{Path: file.Path, Bytes: file.Bytes}}, 1)
		if err != nil || len(sections) != 1 || sections[0].Range.StartByte <= int64(len("package fixture\nfunc Probe")) {
			t.Fatalf("fixture needs a body-only window: %+v, %v", sections, err)
		}
		section := sections[0]
		hit, ok, err := backend.resolveGoQuestionSymbol(ctx, request, section, file)
		if err != nil || !ok || hit.Source == nil || hit.Source.Range.EndByte >= section.Range.StartByte ||
			string(file.Bytes[hit.Source.Range.StartByte:hit.Source.Range.EndByte]) != "Probe" {
			t.Fatalf("body window did not resolve to its indexed identifier: %+v, %t, %v", hit, ok, err)
		}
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

func publishLocateRootsFixture(t *testing.T, ctx context.Context, extra ...model.RelationFact) (*CoreBackend, search.Request, ScopeObservation) {
	t.Helper()
	const worktree, generation, job = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222", "33333333-3333-4333-8333-333333333333"
	const source = "package fixture\nfunc Probe() string { return \"magic probe value\" }\n"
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
	digest := strings.Repeat("b", 64)
	profile := &model.GoProfile{SchemaVersion: 1, Language: "go", Goos: "windows", Goarch: "amd64",
		BuildTags: []string{}, TestsEnabled: true, ModuleRoots: []string{"."}, ToolchainDigest: strings.Repeat("a", 64),
		ProviderDigest: strings.Repeat("c", 64), ModuleMode: "readonly", AnalysisMode: "syntax", DependencyRoots: []string{}}
	profileID, err := model.ProfileDigest(profile, maxBytes)
	if err != nil {
		t.Fatal(err)
	}
	manifest := model.CaptureManifest{SchemaVersion: 1, WorktreeID: worktree, ProfileID: profileID, PolicyDigest: digest,
		ProviderDigest: profile.ProviderDigest, DependencyInputDigests: []string{}}
	var files []snapshot.File
	var classes []index.FileClassification
	var symbols []model.SymbolFact
	relations := extra
	for _, path := range []string{"ReviewOrders.tsx", "constant.go", "method.go", "overlap.go", "routes.ts", "short.go", "unindexed.go", "unique.go"} {
		body, kind := source, "go"
		switch path {
		case "ReviewOrders.tsx":
			body, kind = "function RunScreen() { return 0; }", "typescript"
		case "constant.go":
			body = "package fixture\nconst Signals = \"unowned crisp fragment\"\n"
		case "method.go":
			body = "package fixture\ntype Inspector struct{}\nfunc (Inspector) Inspect() string { return \"method anchor findings\" }\n"
		case "routes.ts":
			body, kind = "/orders OrderScreen", "typescript"
			if len(extra) > 0 {
				body += "\nRunScreen(); // café\n" + "a" + strings.Repeat("界", 614) + "RunScreen();\n"
			}
		case "unique.go":
			body = "package fixture\nfunc Probe() string {\n" + strings.Repeat("\t// padding\n", 60) +
				"\treturn \"magic probe value deep anchor payload\"\n}\n"
		}
		file, err := snapshot.NewFile(path, []byte(body), maxBytes)
		if err != nil {
			t.Fatal(err)
		}
		hash, length := file.ContentHash(), int64(file.Len())
		files = append(files, file)
		classes = append(classes, index.FileClassification{Path: path, Kind: kind})
		manifest.Files = append(manifest.Files, model.ManifestFile{Path: path, Status: "captured", ContentHash: &hash, ByteLength: &length})
		switch path {
		case "ReviewOrders.tsx":
			span := model.ByteRange{StartByte: 9, EndByte: 18}
			symbols = append(symbols, model.SymbolFact{SymbolID: "review-orders-screen", Path: &path, Range: &span,
				Kind: "function", Name: "RunScreen", QualifiedName: path + "#RunScreen", ScopeKey: "screen"})
		case "routes.ts":
			routeSpan := model.ByteRange{StartByte: 0, EndByte: 7}
			componentSpan := model.ByteRange{StartByte: 8, EndByte: 19}
			componentID := "order-screen"
			symbols = append(symbols, model.SymbolFact{SymbolID: "orders-route", Path: &path, Range: &routeSpan,
				Kind: "route", Name: "/orders", QualifiedName: "routes.ts#/orders", ScopeKey: "routes"},
				model.SymbolFact{SymbolID: componentID, Path: &path, Range: &componentSpan,
					Kind: "function", Name: "OrderScreen", QualifiedName: "routes.ts#OrderScreen", ScopeKey: "routes"})
			relations = append(relations, model.RelationFact{RelationID: "route-component", SourceSymbolID: "orders-route", TargetSymbolID: &componentID,
				Kind: "ROUTE_COMPONENT", EvidenceKind: "type_resolved", SitePath: path, Range: componentSpan})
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
	var packages []model.PackageFact
	for _, fixture := range []struct{ path, variant string }{
		{"constant.go", "production"}, {"method.go", "production"}, {"overlap.go", "production"},
		{"overlap.go", "internal_test"}, {"short.go", "production"}, {"unique.go", "production"},
	} {
		pkg := strings.TrimSuffix(fixture.path, ".go")
		analyzed, err := golanganalysis.AnalyzeSyntaxFile(ctx, golanganalysis.SyntaxInput{
			Snapshot: captured, Profile: profile, Path: fixture.path, PackageKey: pkg + "-" + fixture.variant,
			ImportPath: "example.invalid/fixture/" + pkg, ModuleKey: "fixture", PackageName: "fixture", Variant: fixture.variant,
			Scanner: scanner, MaxManifestBytes: maxBytes, MaxFileBytes: maxBytes, MaxNodes: 1000, MaxDepth: 128, MaxFacts: 100, MaxOutputBytes: 1 << 20,
		})
		if err != nil {
			t.Fatalf("analyze %s (%s): %v", fixture.path, fixture.variant, err)
		}
		packages = append(packages, analyzed.Package)
		for _, symbol := range analyzed.Symbols {
			if fixture.path == "short.go" && symbol.Kind == "function" {
				// Keep a name and position match with insufficient identifier coverage.
				symbol.Range.EndByte--
			}
			symbols = append(symbols, symbol)
		}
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
		Packages: packages,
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
	request := search.Request{ProfileID: profileID, GenerationID: generation, Limit: 10, MaxOutputBytes: 65536,
		MaxManifestBytes: maxBytes, MaxFileBytes: maxBytes, Scanner: scanner, AuthorizePath: authorize, AuthorizeGeneration: authorize}
	member := model.ScopeMember{WorktreeID: worktree, ProfileID: profileID, GenerationID: generation, IndexIncarnation: identity.Incarnation,
		SnapshotDigest: snapshotDigest, PolicyDigest: digest, PolicyEpoch: 1}
	scope := ScopeObservation{Vector: model.ScopeVector{Members: []model.ScopeMember{member}},
		Binding: catalog.Binding{Policy: model.PolicyConfig{MaxSourceBytes: maxBytes}, Profile: profile}}
	scope.Vector.Kind, scope.Vector.CatalogIncarnation = "single", job
	scope.Vector.UnavailableMembers = []model.MemberUnavailable{}
	scope.Vector.Members[0].RecordsIncarnation = job
	scope.Vector.Members[0].BindingRevision, scope.Vector.Members[0].RecordEpoch = 1, 1
	scope.Vector.VectorDigest, err = model.ComputeScopeVectorDigest(scope.Vector, 32768)
	if err != nil {
		t.Fatal(err)
	}
	authority := &BoundCoreAuthority{AuthorizeBoundPath: func(ctx context.Context, _ app.CorePrincipal, _ model.PolicyConfig, _ string) error {
		return ctx.Err()
	}}
	return &CoreBackend{Reader: &ScopeReader{Index: store}, Authority: authority,
		limits: model.CoreRuntimeLimits{MaxSourceBytesPerSnapshot: maxBytes, MaxGraphDepth: 3, MaxGraphNodes: 48, MaxGraphEdges: 64}}, request, scope
}

func TestLocateEvidenceReportsCandidateTruncationWithoutCursor(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	backend, searchRequest, scope := publishLocateRootsFixture(t, ctx)
	query := "Probe"
	searchRequest.Mode, searchRequest.Query = "exact", query
	all, err := backend.Reader.Index.Search(ctx, searchRequest)
	if err != nil || len(all.Symbols) <= 3 || all.Truncated {
		t.Fatalf("independent count: candidates=%d truncated=%v err=%v", len(all.Symbols), all.Truncated, err)
	}
	bounded, err := backend.searchLocateEvidenceSymbols(ctx, searchRequest, true)
	if err != nil || len(bounded.Symbols) != 3 || !bounded.Truncated {
		t.Fatalf("bounded search: candidates=%d truncated=%v err=%v", len(bounded.Symbols), bounded.Truncated, err)
	}
	req := model.LocateRequest{Mode: "evidence", Query: &query, Limit: 10, RelationFocus: "dependencies"}
	options := app.CoreCallOptions{RequestID: "11111111-1111-4111-8111-111111111111", MaxOutputBytes: 24576, DeliveryMode: "mcp_dual"}
	blocks, err := backend.locateEvidence(ctx, app.CorePrincipal{}, req, options, scope, searchRequest)
	if err != nil || len(blocks) != 2 || string(blocks[0]) != string(blocks[1]) {
		t.Fatalf("locate blocks=%d err=%v", len(blocks), err)
	}
	var wire struct {
		Pagination json.RawMessage
		Coverage   model.Coverage
		Status     string
	}
	if err := json.Unmarshal(blocks[0], &wire); err != nil {
		t.Fatal(err)
	}
	pagination, err := model.DecodePaginationJSON(wire.Pagination, 24576)
	if err != nil {
		t.Fatal(err)
	}
	if wire.Status != "partial" || !slices.ContainsFunc(wire.Coverage.Gaps, func(g model.Gap) bool { return g.Code == "CANDIDATES_LIMITED" }) ||
		pagination.ReturnedCount != 3 || pagination.EnumerationComplete || !pagination.Truncated ||
		pagination.NextCursor != nil || pagination.OptionalPending != nil || pagination.LimitReason == nil ||
		*pagination.LimitReason != "limit" {
		t.Fatalf("unexpected pagination for 3 of %d candidates: %s", len(all.Symbols), blocks[0])
	}
	if err := model.ValidateContinuationShape(pagination, true, false, nil, 24576); err != nil {
		t.Fatal(err)
	}
}

func TestLocateEvidenceSourceBudgetRetainsFirstProof(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	callee := "review-orders-screen"
	rootBody := "function RunScreen() { RunScreen(); }"
	selfByte := int64(strings.LastIndex(rootBody, "RunScreen"))
	first := model.RelationFact{
		RelationID: "self-call", SourceSymbolID: callee, TargetSymbolID: &callee,
		Kind: "CALLS_DIRECT", EvidenceKind: "type_resolved", SitePath: "ReviewOrders.tsx",
		Range: model.ByteRange{StartByte: selfByte, EndByte: selfByte + int64(len("RunScreen"))},
	}
	externalByte := int64(len("/orders OrderScreen\n"))
	later := model.RelationFact{
		RelationID: "other-call", SourceSymbolID: "order-screen", TargetSymbolID: &callee,
		Kind: "CALLS_DIRECT", EvidenceKind: "type_resolved", SitePath: "routes.ts",
		Range: model.ByteRange{StartByte: externalByte, EndByte: externalByte + int64(len("RunScreen"))},
	}
	query := "RunScreen"
	req := model.LocateRequest{Mode: "evidence", Query: &query, Limit: 1, RelationFocus: "callers"}
	options := app.CoreCallOptions{RequestID: "11111111-1111-4111-8111-111111111111", MaxOutputBytes: 24576, DeliveryMode: "mcp_dual"}
	read := func(backend *CoreBackend, base search.Request, scope ScopeObservation) ([]model.LocateRelation, model.Coverage, error) {
		blocks, err := backend.locateEvidence(ctx, app.CorePrincipal{}, req, options, scope, base)
		if err != nil {
			return nil, model.Coverage{}, err
		}
		if len(blocks) != 2 || string(blocks[0]) != string(blocks[1]) {
			t.Fatalf("expected two equivalent MCP blocks, got %d", len(blocks))
		}
		var wire struct {
			Data     json.RawMessage
			Coverage model.Coverage
		}
		if err := json.Unmarshal(blocks[0], &wire); err != nil {
			return nil, model.Coverage{}, err
		}
		data, err := model.DecodeLocateDataJSON(wire.Data, 24576)
		return data.Relations, wire.Coverage, err
	}
	const smallCap = 64
	baseline, base, scope := publishLocateRootsFixture(t, ctx, first)
	baseline.limits.MaxSourceBytesPerSnapshot = smallCap
	one, _, err := read(baseline, base, scope)
	if err != nil || len(one) != 1 || one[0].Site.Path != first.SitePath {
		t.Fatalf("bounded one-edge control: relations=%d err=%v", len(one), err)
	}
	backend, base, scope := publishLocateRootsFixture(t, ctx, first, later)
	both, _, err := read(backend, base, scope)
	if err != nil || len(both) != 2 || both[0].Site.Path != first.SitePath || both[1].Site.Path != later.SitePath {
		t.Fatalf("ample-cap control: relations=%+v err=%v", both, err)
	}
	backend.limits.MaxSourceBytesPerSnapshot = smallCap
	got, coverage, err := read(backend, base, scope)
	if err != nil || len(got) != 1 || got[0] != one[0] ||
		!slices.ContainsFunc(coverage.Gaps, func(g model.Gap) bool { return g.Code == "LOCATE_RELATION_LIMITED" }) ||
		slices.ContainsFunc(coverage.Gaps, func(g model.Gap) bool { return g.Code == "LOCATE_RELATION_UNPROVEN" }) {
		t.Fatalf("bounded source lost the retained proof or limit gap: %+v, %+v, %v", got, coverage.Gaps, err)
	}
}

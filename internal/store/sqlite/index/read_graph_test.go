package index

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/contextpack"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/model"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/overview"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/policy"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/snapshot"
)

// This fixture uses the actual SQLite staging and publication APIs, with fake
// leases and authority callbacks. No target workspace or process is executed.
func publishedGraphFixture(t *testing.T, relations int, decorate ...func(*model.ProviderBatch)) (context.Context, *Store, *sql.DB, PublishedGraphRequest, model.ScopeVector) {
	t.Helper()
	store, stage := providerStageFixture(t)
	return publishGraphFixture(t, store, stage, relations, decorate...)
}

func publishGraphFixture(t *testing.T, store *Store, stage StageProviderRequest, relations int, decorate ...func(*model.ProviderBatch)) (context.Context, *Store, *sql.DB, PublishedGraphRequest, model.ScopeVector) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	manifest := stage.Capture.Snapshot.Manifest()
	stage.Batch.Packages[0].InputDigest = manifest.SnapshotDigest
	stage.Batch.Relations = nil
	for i := 0; i < relations; i++ {
		rel := providerBatchFixture().Relations[0]
		rel.RelationID = fmt.Sprintf("relation-%03d", i)
		stage.Batch.Relations = append(stage.Batch.Relations, rel)
	}
	if stage.Batch.Relations == nil {
		stage.Batch.Relations = []model.RelationFact{}
	}
	stage.Batch.Diagnostics = []model.DiagnosticFact{{DiagnosticID: "warning", Code: "FIXTURE", Severity: "warning", Message: "Fixture diagnostic.", ScopeDescription: "workspace"}}
	for _, apply := range decorate {
		apply(&stage.Batch)
	}
	if _, err := store.StageProviderBatch(ctx, stage); err != nil {
		t.Fatal(err)
	}
	done := providerDoneFixture(stage)
	done.Sequence = 2
	if err := store.SealProviderStage(ctx, sealRequest(stage, done)); err != nil {
		t.Fatal(err)
	}
	if err := store.PublishProvider(ctx, publishProviderFixture(stage)); err != nil {
		t.Fatal(err)
	}
	if err := store.ReleaseProviderStage(ctx, stage.Capture, stage.Stream, func(context.Context, string, string, string, int64) error { return nil }); err != nil {
		t.Fatal(err)
	}
	member := model.ScopeMember{WorktreeID: manifest.WorktreeID, ProfileID: manifest.ProfileID, GenerationID: stage.Capture.GenerationID, SnapshotDigest: manifest.SnapshotDigest, PolicyDigest: manifest.PolicyDigest, PolicyEpoch: 1, BindingRevision: 1, RecordEpoch: 1, IndexIncarnation: store.identity.Incarnation, RecordsIncarnation: fixtureGeneration}
	scope := model.ScopeVector{Kind: "single", Members: []model.ScopeMember{member}, CatalogIncarnation: fixtureGeneration, UnavailableMembers: []model.MemberUnavailable{}}
	var err error
	scope.VectorDigest, err = model.ComputeScopeVectorDigest(scope, 8192)
	if err != nil {
		t.Fatal(err)
	}
	r := PublishedGraphRequest{Member: member, VectorDigest: scope.VectorDigest, AuthorizeGeneration: func(context.Context, string, string, string, int64) error { return nil }, AuthorizePath: stage.Capture.Authorize, Scanner: stage.Capture.Scanner, MaxManifestBytes: 8192, MaxFileBytes: 1024, MaxSourceBytes: 1024, MaxFactBytes: 65536, MaxFacts: 100}
	return ctx, store, store.writer, r, scope
}

func publishedGraphFixtureWithPaths(t *testing.T, paths []string, decorate func(*model.ProviderBatch)) (context.Context, *Store, *sql.DB, PublishedGraphRequest, model.ScopeVector) {
	t.Helper()
	store, _, begin := beginFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	manifest := begin.Snapshot.Manifest()
	manifest.SnapshotDigest = ""
	main, _ := begin.Snapshot.File("main.go")
	files := []snapshot.File{main}
	classes := []FileClassification{{Path: "main.go", Kind: "go"}}
	for _, path := range paths {
		file, err := snapshot.NewFile(path, []byte("// "+path+"\n"), 1024)
		if err != nil {
			t.Fatal(err)
		}
		hash, length := file.ContentHash(), int64(file.Len())
		manifest.Files = append(manifest.Files, model.ManifestFile{Path: path, Status: "captured", ContentHash: &hash, ByteLength: &length})
		files = append(files, file)
		classes = append(classes, FileClassification{Path: path, Kind: "go"})
	}
	var err error
	begin.Snapshot, err = snapshot.Freeze(manifest, files, 8192, 1024)
	if err != nil {
		t.Fatal(err)
	}
	sort.Slice(classes, func(i, j int) bool { return classes[i].Path < classes[j].Path })
	if err := store.BeginGeneration(ctx, begin); err != nil {
		t.Fatal(err)
	}
	scanner, err := policy.NewScanner(1024)
	if err != nil {
		t.Fatal(err)
	}
	capture := CaptureWrite{GenerationID: begin.GenerationID, JobID: begin.JobID, PolicyEpoch: begin.PolicyEpoch,
		Snapshot: begin.Snapshot, Writer: begin.Writer, Scanner: scanner, MaxManifestBytes: 8192, MaxSourceBytes: 1024, Authorize: CaptureAuthorizer(begin.Authorize)}
	if err := store.StageFiles(ctx, StageFilesRequest{Capture: capture, Files: classes}); err != nil {
		t.Fatal(err)
	}
	stream, err := store.BeginProviderStage(ctx, capture, begin.Authorize)
	if err != nil {
		t.Fatal(err)
	}
	stage := StageProviderRequest{Capture: capture, Stream: stream, Batch: providerBatchFixture(), MaxFrameBytes: 65536}
	return publishGraphFixture(t, store, stage, 0, decorate)
}

func TestRouteNeighborhoodCompletesHandlerPathBeforeSiblings(t *testing.T) {
	ctx, store, _, graph, _ := publishedGraphFixture(t, 0, func(batch *model.ProviderBatch) {
		batch.Symbols[0].Kind = "route"
		template := batch.Symbols[0]
		for _, id := range []string{"page", "button", "handler", "sibling-a", "sibling-b", "sibling-c"} {
			symbol := template
			symbol.SymbolID, symbol.Name, symbol.Kind = id, id, "function"
			batch.Symbols = append(batch.Symbols, symbol)
		}
		add := func(id, from, to, kind, evidence string) {
			relation := providerBatchFixture().Relations[0]
			relation.RelationID, relation.SourceSymbolID, relation.TargetSymbolID = id, from, &to
			relation.Kind, relation.EvidenceKind = kind, evidence
			batch.Relations = append(batch.Relations, relation)
		}
		add("route", "symbol", "page", "ROUTE_COMPONENT", "type_resolved")
		add("button", "page", "button", "RENDERS_JSX", "syntax_exact")
		add("handler", "button", "handler", "BINDS_EVENT", "type_resolved")
		for _, id := range []string{"sibling-a", "sibling-b", "sibling-c"} {
			add(id, "page", id, "RENDERS_COMPONENT", "type_resolved")
		}
	})
	input := PublishedFileRequest{ProfileID: graph.Member.ProfileID, GenerationID: graph.Member.GenerationID,
		AuthorizeGeneration: graph.AuthorizeGeneration, AuthorizePath: graph.AuthorizePath, Scanner: graph.Scanner,
		MaxManifestBytes: graph.MaxManifestBytes, MaxFileBytes: graph.MaxFileBytes}
	result, err := store.ReadNeighborhood(ctx, NeighborhoodRequest{File: input, Root: "symbol", Direction: "outgoing",
		Depth: 4, MaxNodes: 4, MaxEdges: 3, MaxSourceBytes: 1024})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Limited || len(result.Relations) != 3 || result.Relations[2].Kind != "BINDS_EVENT" {
		t.Fatal("viewport budget displaced the route's reachable handler")
	}
}

func TestReadNeighborhoodBoundsRelationsAndAuthorizesCapturedSources(t *testing.T) {
	ctx, store, _, graph, _ := publishedGraphFixture(t, 5)
	request := NeighborhoodRequest{
		File: PublishedFileRequest{ProfileID: graph.Member.ProfileID, GenerationID: graph.Member.GenerationID,
			AuthorizeGeneration: graph.AuthorizeGeneration, AuthorizePath: graph.AuthorizePath, Scanner: graph.Scanner,
			MaxManifestBytes: graph.MaxManifestBytes, MaxFileBytes: graph.MaxFileBytes},
		Root: "symbol", Direction: "both", Depth: 2, MaxNodes: 3, MaxEdges: 2, MaxSourceBytes: 1024,
	}
	result, err := store.ReadNeighborhood(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if result.Generation.SnapshotDigest != graph.Member.SnapshotDigest || len(result.Symbols) != 1 ||
		len(result.Relations) != 2 || !result.Limited || result.Relations[0].RelationID == result.Relations[1].RelationID ||
		len(result.Files) != 1 || len(result.Files["main.go"].Bytes) == 0 {
		t.Fatal("neighborhood lost its snapshot, returned duplicate relations or exceeded its cap")
	}
	denied := errors.New("fixture denied")
	request.File.AuthorizePath = func(context.Context, string, string, string, int64) error { return denied }
	if result, err := store.ReadNeighborhood(ctx, request); !errors.Is(err, denied) || len(result.Symbols) != 0 {
		t.Fatal("neighborhood disclosed facts for a denied source path")
	}
}

func TestReadNeighborhoodAuthorizedRelationsOnlyDoesNotRevealDeniedEdges(t *testing.T) {
	for _, tc := range []struct {
		name, direction, endpointPath, sitePath string
	}{
		{"source", "incoming", "hidden.go", "auxiliary.go"},
		{"target", "outgoing", "hidden.go", "auxiliary.go"},
		{"site", "outgoing", "auxiliary.go", "hidden.go"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			read := func(includeDenied bool) PublishedNeighborhood {
				ctx, store, _, graph, _ := publishedGraphFixtureWithPaths(t, []string{"auxiliary.go", "hidden.go"}, func(batch *model.ProviderBatch) {
					other := batch.Symbols[0]
					other.SymbolID, other.Name, other.Path = "other", "Other", &tc.endpointPath
					batch.Symbols = append(batch.Symbols, other)
					root, otherID := "symbol", "other"
					visible := model.RelationFact{RelationID: "visible", SourceSymbolID: root, TargetSymbolID: &root,
						Kind: "CALLS_INTERFACE", EvidenceKind: "type_resolved", SitePath: "main.go",
						Range: model.ByteRange{StartByte: 0, EndByte: 7}, Reason: "fixture call"}
					batch.Relations = append(batch.Relations, visible)
					if includeDenied {
						for _, id := range []string{"hidden-1", "hidden-2", "hidden-3"} {
							denied := visible
							denied.RelationID, denied.Kind, denied.SitePath = id, "CALLS_DIRECT", tc.sitePath
							if tc.direction == "incoming" {
								denied.SourceSymbolID = otherID
							} else {
								denied.TargetSymbolID = &otherID
							}
							batch.Relations = append(batch.Relations, denied)
						}
					}
				})
				request := authorizedNeighborhoodFixtureRequest(graph, tc.direction)
				request.MaxNodes, request.MaxEdges = 1, 1
				request.MaxSourceBytes = int64(len("package main\n"))
				request.File.AuthorizePath = func(_ context.Context, _, path, _ string, _ int64) error {
					if path == "hidden.go" {
						return fmt.Errorf("fixture denial: %w", policy.ErrDeniedPath)
					}
					return nil
				}
				result, err := store.ReadNeighborhood(ctx, request)
				if err != nil {
					t.Fatal(err)
				}
				return result
			}
			absent, denied := read(false), read(true)
			if len(denied.Relations) != 1 || denied.Relations[0].RelationID != "visible" ||
				len(denied.Symbols) != 1 || denied.Symbols[0].SymbolID != "symbol" ||
				len(denied.Files) != 1 || len(denied.Files["main.go"].Bytes) == 0 || denied.Limited {
				t.Fatalf("expected only the later authorized edge and its source, got %+v", denied)
			}
			if !reflect.DeepEqual(denied.Symbols, absent.Symbols) || !reflect.DeepEqual(denied.Relations, absent.Relations) ||
				!reflect.DeepEqual(denied.Files, absent.Files) || !reflect.DeepEqual(denied.Coverage, absent.Coverage) ||
				denied.Limited != absent.Limited {
				t.Fatalf("denied edge changed the public view: denied=%+v absent=%+v", denied, absent)
			}
			if denied.Coverage.Status != "partial" || len(denied.Coverage.Capabilities) != 1 || len(denied.Coverage.Gaps) != 0 {
				t.Fatalf("expected bounded coverage with provider capability and no workspace gaps: %+v", denied.Coverage)
			}
		})
	}
}

func TestReadNeighborhoodAuthorizedRelationsOnlySkipsCombinedSourceCost(t *testing.T) {
	const endpointPath, sitePath, cheapPath = "endpoint.go", "other-site-long.go", "z.go"
	ctx, store, _, graph, _ := publishedGraphFixtureWithPaths(t, []string{endpointPath, sitePath, cheapPath}, func(batch *model.ProviderBatch) {
		path := endpointPath
		other := batch.Symbols[0]
		other.SymbolID, other.Name, other.Path = "other", "Other", &path
		near := batch.Symbols[0]
		near.SymbolID, near.Name = "near", "Near"
		batch.Symbols = append(batch.Symbols, other, near)
		root, otherID, nearID := "symbol", "other", "near"
		first := model.RelationFact{RelationID: "first", SourceSymbolID: root, TargetSymbolID: &root,
			Kind: "CALLS_DIRECT", EvidenceKind: "type_resolved", SitePath: "main.go",
			Range: model.ByteRange{StartByte: 0, EndByte: 7}, Reason: "fixture call"}
		expensive, cheap := first, first
		expensive.RelationID, expensive.SitePath, expensive.TargetSymbolID = "expensive", sitePath, &otherID
		cheap.RelationID, cheap.SitePath, cheap.TargetSymbolID = "cheap", cheapPath, &nearID
		expensive.Kind, cheap.Kind = "CALLS_INTERFACE", "CALLS_INTERFACE"
		batch.Relations = append(batch.Relations, first, expensive, cheap)
	})
	const rootSize = int64(len("package main\n"))
	const siteSize = len("// " + sitePath + "\n")
	request := authorizedNeighborhoodFixtureRequest(graph, "outgoing")
	request.MaxSourceBytes = rootSize + int64(siteSize)
	result, err := store.ReadNeighborhood(ctx, request)
	if err != nil || !result.Limited || len(result.Symbols) != 2 || result.Symbols[1].SymbolID != "near" || len(result.Files) != 2 ||
		len(result.Files["main.go"].Bytes) == 0 || len(result.Files[cheapPath].Bytes) == 0 ||
		len(result.Relations) != 2 || result.Relations[0].RelationID != "first" || result.Relations[1].RelationID != "cheap" {
		t.Fatalf("over-budget edge consumed source budget or displaced proof: %+v, %v", result, err)
	}

	for _, tc := range []struct {
		name               string
		maxNodes, maxEdges int
	}{
		{"edges", 5, 1},
		{"nodes", 2, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bounded := request
			bounded.Kinds = []string{"CALLS_INTERFACE"}
			bounded.MaxNodes, bounded.MaxEdges = tc.maxNodes, tc.maxEdges
			got, err := store.ReadNeighborhood(ctx, bounded)
			if err != nil || !got.Limited || len(got.Relations) != 1 || got.Relations[0].RelationID != "cheap" {
				t.Fatalf("source overflow consumed a public graph slot: %+v, %v", got, err)
			}
		})
	}

	legacy := request
	legacy.AuthorizedRelationsOnly = false
	if _, err := store.ReadNeighborhood(ctx, legacy); !errors.Is(err, ErrCaptureLimit) {
		t.Fatalf("legacy source overflow: %v", err)
	}
	fileLimited := request
	fileLimited.File.MaxFileBytes = siteSize - 1
	if _, err := store.ReadNeighborhood(ctx, fileLimited); !errors.Is(err, ErrCaptureLimit) {
		t.Fatalf("per-file source overflow: %v", err)
	}
	request.MaxSourceBytes = rootSize - 1
	if _, err := store.ReadNeighborhood(ctx, request); !errors.Is(err, ErrCaptureLimit) {
		t.Fatalf("root source overflow: %v", err)
	}
}

func TestReadNeighborhoodAuthorizedRelationsOnlyPreservesReadChecks(t *testing.T) {
	ctx, store, db, graph, _ := publishedGraphFixture(t, 0, func(batch *model.ProviderBatch) {
		root := "symbol"
		for _, id := range []string{"first", "second"} {
			batch.Relations = append(batch.Relations, model.RelationFact{RelationID: id, SourceSymbolID: root,
				TargetSymbolID: &root, Kind: "CALLS_DIRECT", EvidenceKind: "type_resolved", SitePath: "main.go",
				Range: model.ByteRange{StartByte: 0, EndByte: 7}, Reason: "fixture call"})
		}
	})
	request := authorizedNeighborhoodFixtureRequest(graph, "outgoing")
	request.MaxEdges = 1
	if result, err := store.ReadNeighborhood(ctx, request); err != nil || !result.Limited || len(result.Relations) != 1 {
		t.Fatalf("authorized overflow did not set the edge limit: %+v, %v", result, err)
	}

	revoked := request
	checks := 0
	revoked.File.AuthorizeGeneration = func(context.Context, string, string, string, int64) error {
		checks++
		if checks == 2 {
			return model.ErrScopeChanged
		}
		return nil
	}
	if result, err := store.ReadNeighborhood(ctx, revoked); !errors.Is(err, model.ErrScopeChanged) || len(result.Relations) != 0 {
		t.Fatalf("revoked scope returned a view: %+v, %v", result, err)
	}
	for _, authorityErr := range []error{model.ErrScopeChanged, context.Canceled, errors.Join(policy.ErrDeniedPath, model.ErrScopeChanged)} {
		failedPath := request
		checks := 0
		failedPath.File.AuthorizePath = func(context.Context, string, string, string, int64) error {
			checks++
			if checks > 1 {
				return authorityErr
			}
			return nil
		}
		if result, err := store.ReadNeighborhood(ctx, failedPath); !errors.Is(err, authorityErr) || len(result.Relations) != 0 {
			t.Fatalf("path authority error was suppressed: %+v, %v, want %v", result, err, authorityErr)
		}
	}

	// Simulate storage corruption after publication, preserving the byte length.
	var trigger string
	if err := db.QueryRow(`SELECT sql FROM sqlite_schema WHERE name='content_blob_no_update'`).Scan(&trigger); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DROP TRIGGER content_blob_no_update`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE content_blobs SET bytes=CAST('Package main'||char(10) AS BLOB)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(trigger); err != nil {
		t.Fatal(err)
	}
	if result, err := store.ReadNeighborhood(ctx, request); !errors.Is(err, ErrBlobMismatch) || len(result.Relations) != 0 {
		t.Fatalf("corrupt source returned a view: %+v, %v", result, err)
	}
}

func TestReadNeighborhoodAuthorizedRelationsOnlyValidatesUnresolvedBoundary(t *testing.T) {
	ctx, store, db, graph, _ := publishedGraphFixture(t, 1)
	request := authorizedNeighborhoodFixtureRequest(graph, "outgoing")

	legacy := request
	legacy.AuthorizedRelationsOnly = false
	if result, err := store.ReadNeighborhood(ctx, legacy); err != nil || len(result.Relations) != 1 ||
		result.Relations[0].Kind != "UNRESOLVED_CALL" || result.Relations[0].TargetSymbolID != nil {
		t.Fatalf("expected a published unresolved relation in the legacy view: %+v, %v", result, err)
	}
	if result, err := store.ReadNeighborhood(ctx, request); err != nil || len(result.Relations) != 0 || result.Limited {
		t.Fatalf("legitimate unresolved relation changed the authorized edge result: %+v, %v", result, err)
	}

	// Keep the boundary columns accepted by SQLite, but make the fact claim a
	// resolved kind after publication.
	var trigger string
	if err := db.QueryRow(`SELECT sql FROM sqlite_schema WHERE name='relations_update_frozen'`).Scan(&trigger); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DROP TRIGGER relations_update_frozen`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE relations SET kind='CALLS_DIRECT' WHERE relation_id='relation-000'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(trigger); err != nil {
		t.Fatal(err)
	}
	if result, err := store.ReadNeighborhood(ctx, request); !errors.Is(err, ErrPublishIntegrity) ||
		len(result.Relations) != 0 || len(result.Symbols) != 0 || len(result.Files) != 0 {
		t.Fatalf("corrupt resolved kind with no target did not fail integrity: %+v, %v", result, err)
	}
}

func authorizedNeighborhoodFixtureRequest(graph PublishedGraphRequest, direction string) NeighborhoodRequest {
	return NeighborhoodRequest{File: PublishedFileRequest{ProfileID: graph.Member.ProfileID, GenerationID: graph.Member.GenerationID,
		AuthorizeGeneration: graph.AuthorizeGeneration, AuthorizePath: graph.AuthorizePath, Scanner: graph.Scanner,
		MaxManifestBytes: graph.MaxManifestBytes, MaxFileBytes: graph.MaxFileBytes},
		Root: "symbol", Direction: direction, Depth: 1, MaxNodes: 5, MaxEdges: 4, MaxSourceBytes: 1024, AuthorizedRelationsOnly: true}
}

func TestFocusedGraphSurvivesUnrelatedCatalogBudget(t *testing.T) {
	ctx, store, _, request, scope := publishedGraphFixture(t, 0, func(batch *model.ProviderBatch) {
		for i := range 5 {
			unrelated := batch.Symbols[0]
			unrelated.SymbolID = fmt.Sprintf("unrelated-%02d", i)
			batch.Symbols = append(batch.Symbols, unrelated)
		}
	})
	request.MaxFacts = 3
	if _, err := store.ReadPublishedGraph(ctx, request); !errors.Is(err, ErrCaptureLimit) {
		t.Fatalf("expected complete catalog to exceed the limit: %v", err)
	}
	request.Focus = &PublishedGraphFocus{SymbolID: "symbol"}
	graph, err := store.ReadPublishedGraph(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if len(graph.Symbols) != 1 || len(graph.Packages) != 1 || len(graph.Relations) != 0 ||
		graph.Snapshot.Manifest().SnapshotDigest != request.Member.SnapshotDigest {
		t.Fatalf("focused graph changed identity or included unrelated facts: %+v", graph)
	}
	if err := graph.VerifyCatalog(ctx, scope.Members[0]); err != nil {
		t.Fatal(err)
	}
	denied := errors.New("fixture path denied")
	request.AuthorizePath = func(context.Context, string, string, string, int64) error { return denied }
	if graph, err := store.ReadPublishedGraph(ctx, request); graph != nil || !errors.Is(err, denied) {
		t.Fatalf("focused graph exposed denied source: %v", err)
	}
}

func TestReadPublishedGraphFeedsProjectedTraversal(t *testing.T) {
	ctx, store, db, request, scope := publishedGraphFixture(t, 37)
	var before int64
	if err := db.QueryRow(`SELECT count(*) FROM relations`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	catalog, err := store.ReadPublishedGraph(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	file, ok := catalog.Snapshot.File("main.go")
	if !ok || string(file.Bytes()) != "package main\n" || len(catalog.Packages) != 1 || len(catalog.Symbols) != 1 || len(catalog.Relations) != 37 || len(catalog.Diagnostics) != 1 || catalog.Coverage.Status != "partial" || len(catalog.Coverage.Gaps) != 1 {
		t.Fatal("published source, facts, diagnostic or coverage were lost")
	}
	input := contextpack.Input{Scope: scope, Target: model.SymbolRef{Kind: "symbol", GraphIdentity: model.GraphIdentity{WorktreeID: request.Member.WorktreeID, ProfileID: request.Member.ProfileID, GenerationID: request.Member.GenerationID}, SymbolID: "symbol"}, Snapshot: catalog.Snapshot, Packages: catalog.Packages, Symbols: catalog.Symbols, Relations: catalog.Relations, Coverage: catalog.Coverage, Scanner: request.Scanner, AuthorizeScope: func(context.Context, model.ScopeVector, model.ScopeMember) error { return nil }, AuthorizePath: func(context.Context, model.ScopeMember, string) error { return nil }, VerifyFacts: catalog.VerifyFacts, MaxManifestBytes: 8192, MaxFactBytes: 65536, MaxSourceBytes: 1024, MaxFacts: 100, MaxNodes: 100, MaxEdges: 100, MaxDepth: 2, MaxOutputBytes: 65536}
	binding := contextpack.CursorBinding{Purpose: "list", PrincipalDigest: strings.Repeat("a", 64), BindingDigest: strings.Repeat("b", 64), RequestDigest: strings.Repeat("c", 64), OrderVersion: "projection-v1", Scope: scope}
	var key [32]byte
	for i := range key {
		key[i] = byte(i + 1)
	}
	codec, err := contextpack.NewCursorCodec(key)
	if err != nil {
		t.Fatal(err)
	}
	guard := func(context.Context, contextpack.CursorBinding) error { return nil }
	graph, err := overview.NewProjectedGraph(ctx, input, codec, binding, guard, 100, 100, 65536)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	cursor := ""
	for pages := 0; ; pages++ {
		if pages > 100 {
			t.Fatal("cursor did not terminate")
		}
		page, err := graph.Page(ctx, cursor, binding.PrincipalDigest, guard, 10, 5, 8192)
		if err != nil {
			t.Fatal(err)
		}
		if page.Coverage.Status != "partial" || len(page.Gaps) == 0 {
			t.Fatal("page lost provider coverage or gaps")
		}
		for _, edge := range page.Result.Data.Edges {
			if len(edge.EvidenceRefs) != 1 || seen[edge.EvidenceRefs[0].EvidenceID] {
				t.Fatal("edge lost its unique evidence")
			}
			seen[edge.EvidenceRefs[0].EvidenceID] = true
		}
		if page.Result.NextCursor == nil {
			break
		}
		cursor = *page.Result.NextCursor
	}
	if len(seen) != 37 {
		t.Fatalf("graph lost published relations: got %d", len(seen))
	}
	var after int64
	if err := db.QueryRow(`SELECT count(*) FROM relations`).Scan(&after); err != nil || after != before {
		t.Fatal("read modified the published index")
	}
	input.Symbols = append([]model.SymbolFact(nil), input.Symbols...)
	input.Symbols[0].Name = "changed"
	if result, err := overview.NewProjectedGraph(ctx, input, codec, binding, guard, 100, 100, 65536); err == nil || result != nil {
		t.Fatal("mutated catalog bypassed published fact digest")
	}
	if _, err := db.Exec(`DELETE FROM active_generations WHERE generation_id=?`, request.Member.GenerationID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE generations SET state='RETIRED' WHERE generation_id=?`, request.Member.GenerationID); err != nil {
		t.Fatal(err)
	}
	if page, err := graph.Page(ctx, "", binding.PrincipalDigest, guard, 10, 5, 8192); err == nil || len(page.Result.Data.Edges) != 0 {
		t.Fatal("retired generation leaked a graph page")
	}
}

func TestReadPublishedGraphRejectsLimitsAndRevocation(t *testing.T) {
	ctx, store, _, original, _ := publishedGraphFixture(t, 37)
	tests := []struct {
		name string
		edit func(*PublishedGraphRequest)
		want error
	}{
		{"facts", func(r *PublishedGraphRequest) { r.MaxFacts = 10 }, ErrCaptureLimit},
		{"fact bytes", func(r *PublishedGraphRequest) { r.MaxFactBytes = 1024 }, ErrCaptureLimit},
		{"file bytes", func(r *PublishedGraphRequest) { r.MaxFileBytes = 2 }, ErrCaptureLimit},
		{"source bytes", func(r *PublishedGraphRequest) { r.MaxSourceBytes = 2 }, ErrCaptureLimit},
		{"missing generation", func(r *PublishedGraphRequest) { r.Member.GenerationID = "99999999-9999-4999-8999-999999999999" }, ErrSnapshotUnavailable},
		{"wrong snapshot", func(r *PublishedGraphRequest) { r.Member.SnapshotDigest = strings.Repeat("f", 64) }, ErrCaptureMismatch},
		{"wrong incarnation", func(r *PublishedGraphRequest) { r.Member.IndexIncarnation = "99999999-9999-4999-8999-999999999999" }, ErrInvalidStore},
		{"generation revoked", func(r *PublishedGraphRequest) {
			calls := 0
			r.AuthorizeGeneration = func(context.Context, string, string, string, int64) error {
				calls++
				if calls >= 2 {
					return errFixtureLease
				}
				return nil
			}
		}, errFixtureLease},
		{"path revoked", func(r *PublishedGraphRequest) {
			calls := 0
			r.AuthorizePath = func(context.Context, string, string, string, int64) error {
				calls++
				if calls == 2 {
					return errFixtureLease
				}
				return nil
			}
		}, errFixtureLease},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			r := original
			test.edit(&r)
			got, err := store.ReadPublishedGraph(ctx, r)
			if got != nil || !errors.Is(err, test.want) {
				t.Fatalf("unsafe read: catalog=%v error=%v want=%v", got != nil, err, test.want)
			}
		})
	}
	if got, err := store.ReadPublishedGraph(context.Background(), original); got != nil || !errors.Is(err, ErrInvalidStore) {
		t.Fatal("accepted an unbounded context")
	}
}

func TestReadPublishedGraphRejectsCorruptRange(t *testing.T) {
	ctx, store, db, request, _ := publishedGraphFixture(t, 2)
	// Corrupt only this isolated fixture after publication, bypassing its normal
	// frozen-row trigger so the read-side integrity check is exercised.
	var trigger string
	if err := db.QueryRow(`SELECT sql FROM sqlite_schema WHERE type='trigger' AND name='relations_update_frozen'`).Scan(&trigger); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DROP TRIGGER relations_update_frozen`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE relations SET end_byte=999 WHERE relation_id='relation-000'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(trigger); err != nil {
		t.Fatal(err)
	}
	if result, err := store.ReadPublishedGraph(ctx, request); result != nil || !errors.Is(err, ErrPublishIntegrity) {
		t.Fatalf("corrupt source range accepted: %v", err)
	}
}

func TestReadPublishedGraphChecksUnescapedFactText(t *testing.T) {
	ctx, store, db, request, _ := publishedGraphFixture(t, 1)
	var trigger string
	if err := db.QueryRow(`SELECT sql FROM sqlite_schema WHERE type='trigger' AND name='relations_update_frozen'`).Scan(&trigger); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DROP TRIGGER relations_update_frozen`); err != nil {
		t.Fatal(err)
	}
	// The quoted fixture value is intentionally synthetic. JSON escaping can
	// hide it from a scanner that sees only the serialized representation.
	if _, err := db.Exec(`UPDATE relations SET reason=? WHERE relation_id='relation-000'`, `api_key = "abcdefghijklmnopqrstuvwx"`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(trigger); err != nil {
		t.Fatal(err)
	}
	if result, err := store.ReadPublishedGraph(ctx, request); result != nil || !errors.Is(err, policy.ErrSecretBlocked) {
		t.Fatalf("unescaped sensitive fact was accepted: %v", err)
	}
}

func TestReadPublishedGraphVerifierRechecksAuthority(t *testing.T) {
	ctx, store, _, request, _ := publishedGraphFixture(t, 1)
	allowed := true
	request.AuthorizeGeneration = func(context.Context, string, string, string, int64) error {
		if !allowed {
			return errFixtureLease
		}
		return nil
	}
	result, err := store.ReadPublishedGraph(ctx, request)
	if err != nil || result.VerifyFacts(ctx, request.Member, result.digest) != nil {
		t.Fatalf("valid catalog rejected: %v", err)
	}
	wrong := request.Member
	wrong.RecordEpoch++
	if err := result.VerifyFacts(ctx, wrong, result.digest); !errors.Is(err, ErrCaptureMismatch) {
		t.Fatalf("wrong member accepted: %v", err)
	}
	if err := result.VerifyFacts(ctx, request.Member, strings.Repeat("f", 64)); !errors.Is(err, ErrCaptureMismatch) {
		t.Fatalf("wrong catalog digest accepted: %v", err)
	}
	if err := result.VerifyCatalog(ctx, request.Member); err != nil {
		t.Fatalf("unchanged catalog rejected: %v", err)
	}
	original := result.Symbols[0].Name
	result.Symbols[0].Name = "changed after reading"
	if err := result.VerifyCatalog(ctx, request.Member); !errors.Is(err, ErrCaptureMismatch) {
		t.Fatalf("changed materialization accepted: %v", err)
	}
	result.Symbols[0].Name = original
	allowed = false
	if err := result.VerifyFacts(ctx, request.Member, result.digest); !errors.Is(err, errFixtureLease) {
		t.Fatalf("revoked generation accepted: %v", err)
	}
}

func TestReadPublishedGraphCapturedOnlyReportsUnknown(t *testing.T) {
	store, _, stage := stageFixture(t)
	checkCapturedOnlyGraph(t, store, stage)
}

func TestReadPublishedGraphAuthorizesSparseMetadataWithoutReadingSource(t *testing.T) {
	reason := "OUTSIDE_CAPTURE_SCOPE"
	omitted := model.ManifestFile{Path: "omitted.go", Status: "excluded", ReasonCode: &reason}
	store, _, stage := stageFixture(t, omitted)
	ctx, r := checkCapturedOnlyGraph(t, store, stage)
	pathChecks := 0
	r.AuthorizePath = func(_ context.Context, _, name, _ string, _ int64) error {
		if name != "main.go" {
			return errFixtureLease
		}
		pathChecks++
		return nil
	}
	if got, err := store.ReadPublishedGraph(ctx, r); got != nil || !errors.Is(err, errFixtureLease) {
		t.Fatalf("missing file passed regular authorization: %v", err)
	}
	pathChecks = 0
	metadataChecks := 0
	r.AuthorizeMetadataPath = func(_ context.Context, _, name, _ string, _ int64) error {
		if name != omitted.Path {
			t.Fatalf("routed captured source to metadata authorization: %s", name)
		}
		metadataChecks++
		return nil
	}
	graph, err := store.ReadPublishedGraph(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	if _, found := graph.Snapshot.File(omitted.Path); found || metadataChecks != 2 || pathChecks != 2 {
		t.Fatalf("unexpected source or authorization checks: source=%t metadata=%d path=%d", found, metadataChecks, pathChecks)
	}
	if err := graph.VerifyCatalogPaths(ctx, r.Member); err != nil || metadataChecks != 3 || pathChecks != 3 {
		t.Fatalf("catalog reuse lost its path checks: metadata=%d path=%d error=%v", metadataChecks, pathChecks, err)
	}
	metadataChecks = 0
	r.AuthorizeMetadataPath = func(context.Context, string, string, string, int64) error {
		metadataChecks++
		if metadataChecks == 2 {
			return errFixtureLease
		}
		return nil
	}
	if got, err := store.ReadPublishedGraph(ctx, r); got != nil || !errors.Is(err, errFixtureLease) {
		t.Fatalf("accepted metadata revocation: %v", err)
	}
}

func checkCapturedOnlyGraph(t *testing.T, store *Store, stage StageFilesRequest) (context.Context, PublishedGraphRequest) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	if err := store.StageFiles(ctx, stage); err != nil {
		t.Fatal(err)
	}
	if err := store.PublishCapturedOnly(ctx, publishRequest(stage)); err != nil {
		t.Fatal(err)
	}
	manifest := stage.Capture.Snapshot.Manifest()
	member := model.ScopeMember{WorktreeID: manifest.WorktreeID, ProfileID: manifest.ProfileID, GenerationID: stage.Capture.GenerationID, SnapshotDigest: manifest.SnapshotDigest, PolicyDigest: manifest.PolicyDigest, PolicyEpoch: 1, BindingRevision: 1, RecordEpoch: 1, IndexIncarnation: store.identity.Incarnation, RecordsIncarnation: fixtureGeneration}
	r := PublishedGraphRequest{Member: member, VectorDigest: strings.Repeat("a", 64), AuthorizeGeneration: func(context.Context, string, string, string, int64) error { return nil }, AuthorizePath: stage.Capture.Authorize, Scanner: stage.Capture.Scanner, MaxManifestBytes: 8192, MaxFileBytes: 1024, MaxSourceBytes: 1024, MaxFactBytes: 65536, MaxFacts: 10}
	result, err := store.ReadPublishedGraph(ctx, r)
	if err != nil || result.Coverage.Status != "unknown" || len(result.Coverage.Gaps) != 1 || result.Coverage.Gaps[0].Code != "PROVIDER_NOT_RUN" || len(result.Diagnostics) != 1 || len(result.Relations) != 0 {
		t.Fatalf("captured-only coverage was misrepresented: %v", err)
	}
	return ctx, r
}

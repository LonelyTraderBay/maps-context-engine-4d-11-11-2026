package compose

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"testing"
	"time"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/contracts"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/app"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/model"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/policy"
)

func TestLocateRelationEvidenceDirectionsAndBudget(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	caller, callee := "order-screen", "review-orders-screen"
	target := "RunScreen"
	site := int64(len("/orders OrderScreen\n"))
	edge := model.RelationFact{RelationID: "call", SourceSymbolID: caller, TargetSymbolID: &callee, Kind: "CALLS_DIRECT", EvidenceKind: "type_resolved", SitePath: "routes.ts", Range: model.ByteRange{StartByte: site, EndByte: site + 9}}
	dispatch, ref, long := edge, edge, edge
	dispatch.RelationID, dispatch.Kind = "interface", "CALLS_INTERFACE"
	ref.RelationID, ref.Kind, ref.EvidenceKind = "ref", "REFERS_TO", "syntax_exact"
	long.RelationID = "long"
	long.Range.StartByte += int64(len("RunScreen(); // café\n") + 1 + 3*614)
	long.Range.EndByte = long.Range.StartByte + 9
	lexical := ref
	lexical.RelationID, lexical.EvidenceKind = "lexical", "text_match"
	backend, base, scope := publishLocateRootsFixture(t, ctx, edge, dispatch, ref, long, lexical)
	locate := func(query, focus string, cap int64) (model.LocateData, []model.Gap, int64) {
		t.Helper()
		options := app.CoreCallOptions{RequestID: "11111111-1111-4111-8111-111111111111", MaxOutputBytes: cap, DeliveryMode: "mcp_dual"}
		blocks, err := backend.locateEvidence(ctx, app.CorePrincipal{}, model.LocateRequest{Mode: "evidence", Query: &query, Limit: 1, RelationFocus: focus}, options, scope, base)
		if err != nil || len(blocks) != 2 || !bytes.Equal(blocks[0], blocks[1]) {
			t.Fatalf("lookup %s/%s: %v (%d blocks)", query, focus, err, len(blocks))
		}
		var wire struct {
			Data     json.RawMessage
			Coverage model.Coverage
			Budget   model.Budget
		}
		if err := json.Unmarshal(blocks[0], &wire); err != nil {
			t.Fatal(err)
		}
		data, err := model.DecodeLocateDataJSON(wire.Data, 24576)
		if err != nil || model.ValidateDeliveredBytes(wire.Budget, blocks) != nil || wire.Budget.SerializedBytes > cap {
			t.Fatalf("invalid budget or relation evidence: %v", err)
		}
		return data, wire.Coverage.Gaps, wire.Budget.SerializedBytes
	}
	hasGap := func(gaps []model.Gap, code string) bool {
		return slices.ContainsFunc(gaps, func(g model.Gap) bool { return g.Code == code })
	}
	for _, tc := range []struct {
		q, focus string
		kinds    []string
	}{
		{target, "callers", []string{"CALLS_DIRECT", "CALLS_INTERFACE"}}, {"OrderScreen", "dependencies", []string{"CALLS_DIRECT", "CALLS_INTERFACE", "REFERS_TO"}},
		{target, "dependencies", nil}, {"OrderScreen", "callers", nil},
	} {
		data, gaps, _ := locate(tc.q, tc.focus, 20480)
		if len(data.Relations) != len(tc.kinds) || len(data.Candidates) != 1 || !hasGap(gaps, "PROVIDER_COVERAGE_INCOMPLETE") || hasGap(gaps, "LOCATE_RELATION_UNPROVEN") != (len(tc.kinds) == 0) {
			t.Fatalf("%s/%s: %d relations, gaps=%v", tc.q, tc.focus, len(data.Relations), gaps)
		}
		for i, r := range data.Relations {
			if len(data.Excerpts) != 1 || r.Kind != tc.kinds[i] || r.From.Ref.SymbolID != caller || r.To.Ref.SymbolID != callee || r.ExcerptIndex != 0 || r.Site.Range != edge.Range || data.Excerpts[0].Content != "RunScreen(); // café\n" || r.Kind == "CALLS_INTERFACE" && r.EvidenceKind != "type_resolved" {
				t.Fatalf("wrong edge/site: %+v, %+v", r, data.Excerpts)
			}
		}
	}
	data, gaps, size := locate(target, "callers", 4096)
	t.Logf("4096-byte cap delivered %d bytes across both blocks", size)
	if len(data.Candidates) != 0 || !hasGap(gaps, "LOCATE_RELATION_LIMITED") || len(data.Relations) != 0 || len(data.Excerpts) != 0 {
		t.Fatalf("small dual budget: %+v, %v", data, gaps)
	}
	_, ambiguousGaps, _ := locate("Probe", "callers", 4096)
	if !hasGap(ambiguousGaps, "LOCATE_RELATION_AMBIGUOUS") || !hasGap(ambiguousGaps, "LOCATE_RELATION_UNPROVEN") {
		t.Fatalf("tight budget hid ambiguity or provenance: %v", ambiguousGaps)
	}
	data, gaps, size = locate(target, "callers", 9600)
	t.Logf("9600-byte cap delivered %d bytes across both blocks", size)
	if len(data.Candidates) != 1 || data.Candidates[0].Name != target || len(data.Relations) != 1 || data.Relations[0].Kind != "CALLS_DIRECT" || !hasGap(gaps, "LOCATE_RELATION_LIMITED") {
		t.Fatalf("first evidence pair lost: %d edges, %v", len(data.Relations), gaps)
	}
	scope.Binding.Policy.DeniedGlobs = []string{"routes.ts"}
	data, gaps, _ = locate(target, "callers", 20480)
	if len(data.Relations) != 0 || len(data.Excerpts) != 0 || hasGap(gaps, "LOCATE_RELATION_LIMITED") || !hasGap(gaps, "LOCATE_RELATION_UNPROVEN") {
		t.Fatalf("denied endpoint disclosed: %+v, %v", data, gaps)
	}
	// Five authorized sites on the same short line compete for four slots.
	var five []model.RelationFact
	start := site
	for i := range 5 {
		next := edge
		next.RelationID = fmt.Sprintf("long-%d", i)
		next.Range = model.ByteRange{StartByte: start + int64(i), EndByte: start + int64(i+1)}
		five = append(five, next)
	}
	backend, base, scope = publishLocateRootsFixture(t, ctx, five...)
	data, gaps, _ = locate(target, "callers", 20480)
	if len(data.Relations) != 4 || len(data.Excerpts) != 1 || !hasGap(gaps, "LOCATE_RELATION_LIMITED") {
		t.Fatalf("four-edge bound: %d relations, %d excerpts, %v", len(data.Relations), len(data.Excerpts), gaps)
	}
	if data.Relations[3].Site.Range != five[3].Range {
		t.Fatal("unstable site order")
	}
	early := edge
	early.Range.StartByte = site + int64(len("RunScreen(); // café\n")) + 1
	early.Range.EndByte = early.Range.StartByte + 3
	backend, base, scope = publishLocateRootsFixture(t, ctx, early)
	data, _, _ = locate(target, "callers", 20480)
	if len(data.Relations) != 1 || len(data.Excerpts) != 1 {
		t.Fatal("lost a site early in a long line")
	}
	x := data.Excerpts[0]
	if !utf8.ValidString(x.Content) || len(x.Content) != 1798 || x.Content[0] != 'a' {
		t.Fatal("clipped excerpt lost UTF-8 boundary or site ordering")
	}
	// Four direct calls on the long line precede the short interface call.
	mixed := []model.RelationFact{dispatch}
	for i := range 4 {
		next := early
		next.RelationID = fmt.Sprintf("big-%d", i)
		next.Range.StartByte += int64(3 * i)
		next.Range.EndByte += int64(3 * i)
		mixed = append(mixed, next)
	}
	backend, base, scope = publishLocateRootsFixture(t, ctx, mixed...)
	data, gaps, _ = locate(target, "callers", 9600)
	if len(data.Relations) != 1 || data.Relations[0].Kind != "CALLS_INTERFACE" ||
		len(data.Excerpts) != 1 || data.Excerpts[data.Relations[0].ExcerptIndex].Content != "RunScreen(); // café\n" ||
		len(data.Candidates) != 1 || len(data.Candidates[0].SourceRefs) != 1 || !hasGap(gaps, "LOCATE_RELATION_LIMITED") {
		t.Fatalf("missing later affordable proof: relations=%d gaps=%v", len(data.Relations), gaps)
	}
}

func TestLocateRelationResponseRechecksEndpointPolicy(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	callee := "review-orders-screen"
	source := model.RelationFact{RelationID: "call", SourceSymbolID: "order-screen", TargetSymbolID: &callee, Kind: "CALLS_DIRECT", EvidenceKind: "type_resolved", SitePath: "routes.ts", Range: model.ByteRange{StartByte: 20, EndByte: 29}}
	backend, base, scope := publishLocateRootsFixture(t, ctx, source)
	target := "RunScreen"
	options := app.CoreCallOptions{RequestID: "11111111-1111-4111-8111-111111111111", MaxOutputBytes: 20480, DeliveryMode: "mcp_dual"}
	lookup := model.LocateRequest{Mode: "evidence", Query: &target, Limit: 1, RelationFocus: "callers"}
	blocks, err := backend.locateEvidence(ctx, app.CorePrincipal{}, lookup, options, scope, base)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct{ Data json.RawMessage }
	if err := json.Unmarshal(blocks[0], &wire); err != nil {
		t.Fatal(err)
	}
	data, err := model.DecodeLocateDataJSON(wire.Data, 20480)
	if err != nil || len(data.Relations) != 1 {
		t.Fatalf("expected an authorized relation before revocation: %v", err)
	}
	r := data.Relations[0]
	for _, deniedRef := range []model.SourceRef{r.From.SourceRef, r.To.SourceRef, r.Site} {
		err := authorizeLocateDataRefs(data, func(ref model.GraphRef) error { _, err := model.MatchPinnedMember(scope.Vector, ref, nil); return err }, func(refs []model.SourceRef) error {
			if slices.Contains(refs, deniedRef) {
				return policy.ErrDeniedPath
			}
			return nil
		})
		if !errors.Is(err, policy.ErrDeniedPath) {
			t.Fatalf("did not recheck %v: %v", deniedRef, err)
		}
	}
	backend.Authority.AuthorizeBoundPath = func(ctx context.Context, _ app.CorePrincipal, _ model.PolicyConfig, name string) error {
		if name == source.SitePath {
			return errors.New("authority unavailable")
		}
		return ctx.Err()
	}
	blocks, err = backend.locateEvidence(ctx, app.CorePrincipal{}, lookup, options, scope, base)
	if len(blocks) != 0 || !errors.Is(err, app.ErrValidationAuthority) {
		t.Fatalf("lost generic authority failure: %d blocks, %v", len(blocks), err)
	}
}

func TestLocateRelationSuggestsExactOmittedCaller(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	const caller = "routes.ts#/orders"
	callee := "review-orders-screen"
	var facts []model.RelationFact
	for i := range 5 {
		id := "order-screen"
		if i == 4 {
			id = "orders-route"
		}
		start := int64(20 + i)
		facts = append(facts, model.RelationFact{RelationID: fmt.Sprintf("call-%d", i), SourceSymbolID: id,
			TargetSymbolID: &callee, Kind: "CALLS_DIRECT", EvidenceKind: "type_resolved", SitePath: "routes.ts",
			Range: model.ByteRange{StartByte: start, EndByte: start + 1}})
	}
	registry, err := contracts.LoadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, site string
		disclose   bool
		deny       bool
	}{
		{name: "existing site file", site: "routes.ts", disclose: true},
		{name: "new site file", site: "unique.go"},
		{name: "denied site file", site: "unique.go", deny: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			facts[4].SitePath = tc.site
			backend, base, scope := publishLocateRootsFixture(t, ctx, facts...)
			if tc.deny {
				scope.Binding.Policy.DeniedGlobs = []string{tc.site}
			}
			locate := func(query, focus string) model.Response {
				t.Helper()
				options := app.CoreCallOptions{RequestID: "11111111-1111-4111-8111-111111111111", MaxOutputBytes: 20480, DeliveryMode: "mcp_dual"}
				request := model.LocateRequest{Mode: "evidence", Query: &query, Limit: 1, RelationFocus: focus}
				blocks, err := backend.locateEvidence(ctx, app.CorePrincipal{}, request, options, scope, base)
				if err != nil {
					t.Fatal(err)
				}
				wire, err := registry.DecodeResponse(contracts.MCP, "mce4d_locate", blocks[0], 20480, 4)
				if err != nil || model.ValidateDeliveredBytes(wire.Budget, blocks) != nil {
					t.Fatalf("invalid delivered wire: %v", err)
				}
				return wire
			}
			wire := locate("RunScreen", "callers")
			data := wire.Data.(model.LocateData)
			if len(data.Relations) != 4 || len(data.Excerpts) != 1 {
				t.Fatalf("expected four retained proofs with one excerpt, got %d relations and %d excerpts", len(data.Relations), len(data.Excerpts))
			}
			for i, r := range data.Relations {
				if r.From.Ref.SymbolID != "order-screen" || r.Site.Range != facts[i].Range {
					t.Fatalf("unexpected relation at %d: %+v", i, r)
				}
			}
			var reason string
			for _, gap := range wire.Coverage.Gaps {
				if gap.Code == "LOCATE_RELATION_LIMITED" {
					reason = gap.Reason
				}
			}
			if got := strings.Contains(reason, "relation_focus=dependencies") && strings.Contains(reason, caller); got != tc.disclose {
				t.Fatalf("unexpected recovery reason %q", reason)
			}
			if !tc.disclose {
				return
			}
			followup := locate(caller, "dependencies").Data.(model.LocateData)
			if len(followup.Relations) != 1 || followup.Relations[0].From.QualifiedName != caller || followup.Relations[0].To.Ref.SymbolID != callee {
				t.Fatalf("exact dependencies missed the omitted edge: %+v", followup.Relations)
			}
		})
	}
}

func TestLocateRelationHintPreservesFittedProofs(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	callee := "review-orders-screen"
	edge := model.RelationFact{RelationID: "call", SourceSymbolID: "order-screen", TargetSymbolID: &callee, Kind: "CALLS_DIRECT", EvidenceKind: "type_resolved", SitePath: "routes.ts", Range: model.ByteRange{StartByte: 20, EndByte: 29}}
	backend, base, scope := publishLocateRootsFixture(t, ctx, edge)
	query := "RunScreen"
	lookup := model.LocateRequest{Mode: "evidence", Query: &query, Limit: 1, RelationFocus: "callers"}
	opts := app.CoreCallOptions{RequestID: "11111111-1111-4111-8111-111111111111", MaxOutputBytes: 20480, DeliveryMode: "mcp_dual"}
	blocks, err := backend.locateEvidence(ctx, app.CorePrincipal{}, lookup, opts, scope, base)
	if err != nil {
		t.Fatal(err)
	}
	registry, err := contracts.LoadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	decode := func(blocks [][]byte) model.Response {
		t.Helper()
		r, err := registry.DecodeResponse(contracts.MCP, "mce4d_locate", blocks[0], 20480, 4)
		if err != nil || model.ValidateDeliveredBytes(r.Budget, blocks) != nil {
			t.Fatalf("invalid delivered wire: %v", err)
		}
		return r
	}
	response := decode(blocks)
	data := response.Data.(model.LocateData)
	first := locateRelationProof{relation: data.Relations[0], excerpt: data.Excerpts[0]}
	response.Data = model.LocateData{Operation: data.Operation, Candidates: data.Candidates}
	var proofs []locateRelationProof
	for i := range 4 {
		p := first
		p.relation.Site.Range = model.ByteRange{StartByte: 20 + int64(i), EndByte: 21 + int64(i)}
		proofs = append(proofs, p)
	}
	caller := func(id, name string) locateRelationProof {
		p := first
		p.relation.From.Ref.SymbolID = id
		p.relation.From.QualifiedName = name
		p.relation.From.SourceRef.Range = model.ByteRange{StartByte: 0, EndByte: 7}
		return p
	}
	newFile := caller("new-file", "other.ts#NewFile")
	newFile.relation.From.SourceRef.Path = "other.ts"
	newCapture := caller("new-capture", "routes.ts#NewCapture")
	newCapture.relation.Site.ContentHash = strings.Repeat("a", 64)
	otherRoot := caller("different-target", "routes.ts#OtherRoot")
	otherRoot.relation.To.Ref.SymbolID = "other-target"
	const unicodeCaller = "routes.ts#/orders-\U000e0067"
	proofs = append(proofs, first, newFile, newCapture, otherRoot,
		caller("plain", "Unqualified"), caller("long", "routes.ts#"+strings.Repeat("a", 256)),
		caller("control", "routes.ts#Bad\nName"), caller("blocked", "routes.ts#password=0123456789abcdef"),
		caller("fifth", "routes.ts#FirstOmitted"), caller("repeat", "routes.ts#FirstOmitted"),
		caller("sixth", unicodeCaller), caller("seventh", "routes.ts#ThirdOmitted"))
	fit := func(scanner *policy.Scanner) [][]byte {
		t.Helper()
		blocks, err := fitLocateRelations(response, proofs, false, scanner)
		if err != nil {
			t.Fatal(err)
		}
		return blocks
	}
	plain := decode(fit(nil)).Data.(model.LocateData)
	hinted := decode(fit(base.Scanner))
	got := hinted.Data.(model.LocateData)
	if len(plain.Relations) != 4 || !slices.Equal(got.Relations, plain.Relations) || !slices.Equal(got.Excerpts, plain.Excerpts) {
		t.Fatal("hint changed retained relation order or excerpts")
	}
	const prefix = "Evidence limited. For omitted callers, try mode=evidence, relation_focus=dependencies and one exact query: "
	i := slices.IndexFunc(hinted.Coverage.Gaps, func(g model.Gap) bool { return g.Code == "LOCATE_RELATION_LIMITED" })
	if i < 0 || !strings.HasPrefix(hinted.Coverage.Gaps[i].Reason, prefix) || len(hinted.Coverage.Gaps[i].SourceRefs) != 0 {
		t.Fatalf("wrong limited relation recovery: %+v", hinted.Coverage.Gaps)
	}
	queries := strings.TrimSuffix(strings.TrimPrefix(hinted.Coverage.Gaps[i].Reason, prefix), ".")
	var exact []string
	if err := json.Unmarshal([]byte("["+queries+"]"), &exact); err != nil || !slices.Equal(exact, []string{"routes.ts#FirstOmitted", unicodeCaller}) {
		t.Fatalf("hint must contain full JSON query strings: %q: %v", queries, err)
	}
	response.Budget.MaxOutputBytes = decode(fit(nil)).Budget.SerializedBytes
	tight := fit(nil)
	if len(decode(tight).Data.(model.LocateData).Relations) != 4 || !slices.EqualFunc(tight, fit(base.Scanner), bytes.Equal) {
		t.Fatal("optional hint displaced a retained proof or changed the tight-budget response")
	}
}

func TestLocateRelationCompactProofAndCandidateAuthorization(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	callee := "review-orders-screen"
	edge := model.RelationFact{RelationID: "call", SourceSymbolID: "order-screen", TargetSymbolID: &callee, Kind: "CALLS_DIRECT", EvidenceKind: "type_resolved", SitePath: "routes.ts", Range: model.ByteRange{StartByte: 20, EndByte: 29}}
	backend, base, scope := publishLocateRootsFixture(t, ctx, edge)
	query := "RunScreen"
	lookup := model.LocateRequest{Mode: "evidence", Query: &query, Limit: 1, RelationFocus: "callers"}
	opts := app.CoreCallOptions{RequestID: "11111111-1111-4111-8111-111111111111", MaxOutputBytes: 20480, DeliveryMode: "mcp_dual"}
	blocks, err := backend.locateEvidence(ctx, app.CorePrincipal{}, lookup, opts, scope, base)
	if err != nil {
		t.Fatal(err)
	}
	registry, err := contracts.LoadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	response, err := registry.DecodeResponse(contracts.MCP, "mce4d_locate", blocks[0], 20480, 4)
	if err != nil {
		t.Fatal(err)
	}
	full := response.Data.(model.LocateData)
	if len(full.Candidates) != 1 || len(full.Candidates[0].SourceRefs) != 1 || len(full.Relations) != 1 || len(full.Excerpts) != 1 {
		t.Fatal("fixture needs one complete proof")
	}
	proof := locateRelationProof{relation: full.Relations[0], excerpt: full.Excerpts[0]}
	candidates := model.LocateData{Operation: "locate", Candidates: full.Candidates}
	response.Data = candidates
	// Measure the fully compact wire with all mandatory gaps, the candidate's
	// original declaration, and optionally its first relation and excerpt.
	compact := response
	compact.Coverage.Capabilities = []model.Capability{}
	compact.Coverage.Gaps = slices.Clone(compact.Coverage.Gaps)
	appendGraphGap(&compact, "LOCATE_RELATION_LIMITED", "Evidence limited.")
	capFor := func(data model.LocateData) int64 {
		t.Helper()
		expected := compact
		expected.Data = data
		for {
			blocks, err := encodeResponse(expected)
			if err != nil {
				t.Fatal(err)
			}
			size := int64(len(blocks[0]) + len(blocks[1]))
			if size == expected.Budget.MaxOutputBytes {
				return size
			}
			expected.Budget.MaxOutputBytes = size
		}
	}
	candidateCap, pairCap := capFor(candidates), capFor(full)
	appendGraphGap(&response, "LEXICAL_CANDIDATES", "A question returns ranked symbol candidates.")
	for _, name := range []string{"scopes", "syntax", "calls", "references", "types"} {
		response.Coverage.Capabilities = append(response.Coverage.Capabilities, model.Capability{Name: name, ProviderID: "fixture", ProviderVersion: "1", Status: "partial"})
	}
	for _, tc := range []struct {
		name                  string
		cap                   int64
		candidates, relations int
	}{
		{"candidate below minimum", candidateCap - 1, 0, 0}, {"candidate only", candidateCap, 1, 0},
		{"pair below minimum", pairCap - 1, 1, 0}, {"pair fits exactly", pairCap, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := response
			r.Budget.MaxOutputBytes = tc.cap
			second := proof
			second.relation.Kind = "CALLS_INTERFACE"
			blocks, err := fitLocateRelations(r, []locateRelationProof{proof, second}, false, nil)
			if err != nil {
				t.Fatal(err)
			}
			wire, err := registry.DecodeResponse(contracts.MCP, "mce4d_locate", blocks[0], int(tc.cap), 4)
			if err != nil || model.ValidateDeliveredBytes(wire.Budget, blocks) != nil {
				t.Fatalf("invalid delivered wire: %v", err)
			}
			data := wire.Data.(model.LocateData)
			if len(data.Candidates) != tc.candidates || len(data.Relations) != tc.relations || len(data.Excerpts) != tc.relations {
				t.Errorf("cap %d: candidates=%d relations=%d excerpts=%d", tc.cap, len(data.Candidates), len(data.Relations), len(data.Excerpts))
			}
			if len(data.Candidates) == 0 {
				return
			}
			if !slices.Equal(data.Candidates[0].SourceRefs, candidates.Candidates[0].SourceRefs) {
				t.Error("compact candidate lost its declaration")
			}
			if tc.name == "pair fits exactly" && (wire.Budget.SerializedBytes != pairCap || data.Relations[0].Kind != "CALLS_DIRECT") {
				t.Errorf("did not use exact compact proof boundary: got %d want %d", wire.Budget.SerializedBytes, pairCap)
			}
			if tc.name != "candidate only" {
				return
			}
			revoked := candidates.Candidates[0].SourceRefs[0]
			denied := false
			backend.Authority.AuthorizeBoundPath = func(ctx context.Context, _ app.CorePrincipal, _ model.PolicyConfig, name string) error {
				if name == revoked.Path {
					denied = true
					return policy.ErrDeniedPath
				}
				return ctx.Err()
			}
			err = authorizeLocateDataRefs(data, func(ref model.GraphRef) error { _, err := model.MatchPinnedMember(scope.Vector, ref, nil); return err }, func(refs []model.SourceRef) error {
				for _, ref := range refs {
					if _, err := model.MatchPinnedSource(scope.Vector, ref, nil, 32768); err != nil {
						return err
					}
					if err := backend.Authority.boundPath(ctx, app.CorePrincipal{}, scope.Binding.Policy, ref.Path); err != nil {
						return err
					}
				}
				return nil
			})
			if !denied || !errors.Is(err, ErrAuthority) {
				t.Errorf("revoked declaration was deliverable: checked=%v error=%v", denied, err)
			}
		})
	}
}

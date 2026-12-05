package compose

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/app"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/contextpack"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/model"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/policy"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/search"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/store/sqlite/index"
)

const maxLocateRelations = 4
const maxLocateProofsScanned = 16

type locateRelationProof struct {
	relation  model.LocateRelation
	excerpt   model.LocatedExcerpt
	rootIndex int
}

func (b *CoreBackend) locateRelations(ctx context.Context, request model.LocateRequest, response model.Response, scope ScopeObservation, base search.Request, roots []search.SymbolHit) ([][]byte, error) {
	m := scope.Vector.Members[0]
	checkPath := func(ctx context.Context, worktree, name, digest string, epoch int64) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if worktree != m.WorktreeID || digest != m.PolicyDigest || epoch != m.PolicyEpoch {
			return ErrScopeChanged
		}
		if err := policy.CheckConfiguredPath(name, scope.Binding.Policy.DeniedGlobs); err != nil {
			return err
		}
		return base.AuthorizePath(ctx, worktree, name, digest, epoch)
	}
	n := index.NeighborhoodRequest{
		File: index.PublishedFileRequest{ProfileID: m.ProfileID, GenerationID: m.GenerationID,
			AuthorizeGeneration: base.AuthorizeGeneration, AuthorizePath: checkPath,
			Scanner: base.Scanner, MaxManifestBytes: base.MaxManifestBytes, MaxFileBytes: base.MaxFileBytes},
		Depth: 1, MaxNodes: int(min(48, b.limits.MaxGraphNodes)), MaxEdges: int(min(64, b.limits.MaxGraphEdges)),
		MaxSourceBytes:          min(8<<20, scope.Binding.Policy.MaxSourceBytes, b.limits.MaxSourceBytesPerSnapshot),
		AuthorizedRelationsOnly: true, Kinds: []string{"CALLS_DIRECT", "CALLS_INTERFACE"},
	}
	switch request.RelationFocus {
	case "callers":
		n.Direction = "incoming"
	case "dependencies":
		n.Direction = "outgoing"
		n.Kinds = append(n.Kinds, "REFERS_TO")
	default:
		return nil, app.ErrCoreInput
	}
	var proofs []locateRelationProof
	seen := make(map[string]bool)
	limited, partial := false, false
	for i, root := range roots {
		if root.Source == nil || root.Symbol.Kind == "file" {
			continue
		}
		n.Root = root.Symbol.SymbolID
		view, err := b.Reader.Index.ReadNeighborhood(ctx, n)
		if err != nil {
			return nil, coreStoreError(err)
		}
		g := view.Generation
		if g.Identity.WorktreeID != m.WorktreeID || g.Identity.Incarnation != m.IndexIncarnation ||
			g.GenerationID != m.GenerationID || g.ProfileID != m.ProfileID || g.SnapshotDigest != m.SnapshotDigest ||
			g.PolicyDigest != m.PolicyDigest || g.PolicyEpoch != m.PolicyEpoch {
			return nil, ErrScopeChanged
		}
		endpoints := locateRelationEndpoints(m, view)
		if endpoint, ok := endpoints[n.Root]; !ok || endpoint.SourceRef != *root.Source {
			return nil, ErrScopeChanged
		}
		response.Coverage.Capabilities = view.Coverage.Capabilities
		partial = partial || view.Coverage.Status != "supported_scope_complete"
		limited = limited || view.Limited
		// The store orders each root's authorized edges by kind, site and ID.
		for _, edge := range view.Relations {
			if seen[edge.RelationID] || edge.TargetSymbolID == nil {
				continue
			}
			// Legacy REFERS_TO facts can carry only a text match or unresolved evidence.
			switch edge.EvidenceKind {
			case "syntax_exact", "type_resolved", "type_possible":
			default:
				continue
			}
			from, fromOK := endpoints[edge.SourceSymbolID]
			to, toOK := endpoints[*edge.TargetSymbolID]
			if !fromOK || !toOK || !slices.Contains(n.Kinds, edge.Kind) ||
				n.Direction == "incoming" && to.Ref.SymbolID != n.Root || n.Direction == "outgoing" && from.Ref.SymbolID != n.Root {
				continue
			}
			file, ok := view.Files[edge.SitePath]
			if !ok {
				continue
			}
			span, line := numberedSourceLines(file.Bytes, edge.Range, 8)
			if line == 0 || span.StartByte > edge.Range.StartByte || span.EndByte < edge.Range.EndByte {
				limited = true
				continue
			}
			content := file.Bytes[span.StartByte:span.EndByte]
			if !utf8.Valid(content) {
				continue
			}
			site := model.SourceRef{WorktreeID: m.WorktreeID, ProfileID: m.ProfileID, GenerationID: m.GenerationID, Path: edge.SitePath, ContentHash: file.ContentHash, Range: edge.Range}
			excerptRef := site
			excerptRef.Range = span
			seen[edge.RelationID] = true
			if len(proofs) == maxLocateProofsScanned {
				limited = true
				continue
			}
			proofs = append(proofs, locateRelationProof{rootIndex: i,
				relation: model.LocateRelation{From: from, To: to, Kind: edge.Kind, EvidenceKind: edge.EvidenceKind, Site: site},
				excerpt:  model.LocatedExcerpt{SourceRef: excerptRef, StartLine: line, Content: string(content)},
			})
		}
	}
	response.Coverage.ScopeDescription = "Authorized one-step relations."
	if partial {
		appendGraphGap(&response, "PROVIDER_COVERAGE_INCOMPLETE", "Bounded analyzer coverage.")
	}
	if len(proofs) == 0 && !slices.ContainsFunc(response.Coverage.Gaps, func(g model.Gap) bool { return g.Code == "LOCATE_RELATION_UNPROVEN" }) {
		appendGraphGap(&response, "LOCATE_RELATION_UNPROVEN", "No verified relation in this scope.")
	}
	var callerQueryScanner *policy.Scanner
	if n.Direction == "incoming" {
		callerQueryScanner = base.Scanner
	}
	return fitLocateRelations(response, proofs, limited, callerQueryScanner)
}

func locateRelationEndpoints(m model.ScopeMember, view index.PublishedNeighborhood) map[string]model.LocateRelationEndpoint {
	identity := model.GraphIdentity{WorktreeID: m.WorktreeID, ProfileID: m.ProfileID, GenerationID: m.GenerationID}
	endpoints := make(map[string]model.LocateRelationEndpoint, len(view.Symbols))
	for _, sym := range view.Symbols {
		if sym.Path == nil || sym.Range == nil || sym.Range.StartByte >= sym.Range.EndByte {
			continue
		}
		file, ok := view.Files[*sym.Path]
		if !ok {
			continue
		}
		ref := model.SourceRef{WorktreeID: m.WorktreeID, ProfileID: m.ProfileID, GenerationID: m.GenerationID, Path: *sym.Path, ContentHash: file.ContentHash, Range: *sym.Range}
		endpoints[sym.SymbolID] = model.LocateRelationEndpoint{
			Ref:           model.SymbolRef{Kind: "symbol", GraphIdentity: identity, SymbolID: sym.SymbolID},
			QualifiedName: sym.QualifiedName, SourceRef: ref,
		}
	}
	return endpoints
}

func fitLocateRelations(response model.Response, proofs []locateRelationProof, limited bool, callerQueryScanner *policy.Scanner) ([][]byte, error) {
	base := response.Data.(model.LocateData)
	candidates, snippets := base.Candidates, base.Excerpts
	selected := proofs[:min(len(proofs), maxLocateRelations)]
	limited = limited || len(proofs) > len(selected)
	encode := func(selected []locateRelationProof, candidates []model.Candidate, final bool) ([][]byte, error) {
		wire := response
		data := model.LocateData{Operation: base.Operation, Candidates: candidates}
		addExcerpt := func(x model.LocatedExcerpt) int {
			i := slices.IndexFunc(data.Excerpts, func(y model.LocatedExcerpt) bool { return x.SourceRef == y.SourceRef })
			if i >= 0 {
				return i
			}
			data.Excerpts = append(data.Excerpts, x)
			return len(data.Excerpts) - 1
		}
		for _, proof := range selected {
			if proof.rootIndex >= len(candidates) {
				continue
			}
			relation := proof.relation
			relation.ExcerptIndex = addExcerpt(proof.excerpt)
			data.Relations = append(data.Relations, relation)
		}
		for _, x := range snippets {
			addExcerpt(x)
		}
		wire.Data = data
		wire.Pagination.ReturnedCount = int64(len(candidates))
		if len(candidates) < len(base.Candidates) {
			reason := "output_budget"
			wire.Pagination.Truncated = true
			wire.Pagination.EnumerationComplete = false
			wire.Pagination.OptionalPending = nil
			wire.Pagination.LimitReason = &reason
		}
		blocks, err := encodeResponse(wire)
		if err == nil && final && limited && callerQueryScanner != nil {
			blocks = addLocateCallerHint(wire, data.Relations, proofs, callerQueryScanner, blocks)
		}
		return blocks, err
	}
	marked, compact := false, false
	for {
		if limited && !marked {
			appendGraphGap(&response, "LOCATE_RELATION_LIMITED", "Evidence limited.")
			marked = true
		}
		blocks, err := encode(selected, candidates, true)
		if !errors.Is(err, contextpack.ErrBudgetTooSmall) {
			return blocks, err
		}
		limited = true
		switch {
		case len(snippets) > 0:
			snippets = snippets[:len(snippets)-1]
		case len(response.Coverage.Capabilities) > 0:
			response.Coverage.Capabilities = []model.Capability{}
		case !compact:
			// Preserve the relation-specific gaps. Legacy lookup hints and warnings
			// can repeat the same ambiguity and limit in a minimum-size envelope.
			response.Warnings = slices.DeleteFunc(slices.Clone(response.Warnings), func(g model.Gap) bool { return g.Code == "AMBIGUOUS_SYMBOL" })
			response.Coverage.Gaps = slices.DeleteFunc(slices.Clone(response.Coverage.Gaps), func(g model.Gap) bool {
				switch g.Code {
				case "LEXICAL_CANDIDATES", "GO_QUESTION_CANDIDATES", "CANDIDATES_LIMITED":
					return true
				}
				return false
			})
			for i := range response.Coverage.Gaps {
				g := &response.Coverage.Gaps[i]
				switch g.Code {
				case "LOCATE_RELATION_AMBIGUOUS":
					g.Reason = "Narrow by file."
				case "LOCATE_RELATION_UNPROVEN":
					g.Reason = "No verified edge."
				}
			}
			compact = true
		case len(selected) > 0:
			// Fit whole pairs in priority order with their owning declarations.
			selected = nil
			rootsNeeded := 0
			for _, proof := range proofs {
				count := max(rootsNeeded, proof.rootIndex+1)
				trial := append(selected, proof)
				_, err := encode(trial, candidates[:count], false)
				if errors.Is(err, contextpack.ErrBudgetTooSmall) {
					continue
				}
				if err != nil {
					return nil, err
				}
				selected, rootsNeeded = trial, count
				if len(selected) == maxLocateRelations {
					break
				}
			}
			for len(candidates) > rootsNeeded {
				blocks, err := encode(selected, candidates, true)
				if !errors.Is(err, contextpack.ErrBudgetTooSmall) {
					return blocks, err
				}
				candidates = candidates[:len(candidates)-1]
			}
		case len(candidates) > 1:
			candidates = candidates[:len(candidates)-1]
		case len(candidates) > 0:
			// Candidate declarations are needed for the final path authorization.
			candidates = candidates[:0]
		default:
			return nil, err
		}
	}
}

func addLocateCallerHint(response model.Response, delivered []model.LocateRelation, proofs []locateRelationProof, scanner *policy.Scanner, blocks [][]byte) [][]byte {
	gap := slices.IndexFunc(response.Coverage.Gaps, func(g model.Gap) bool { return g.Code == "LOCATE_RELATION_LIMITED" })
	if gap < 0 || len(delivered) == 0 {
		return blocks
	}
	var queries []string
	for _, proof := range proofs {
		r := proof.relation
		name := r.From.QualifiedName
		if len(name) > 256 || !strings.ContainsAny(name, ".#") || strings.IndexFunc(name, unicode.IsControl) >= 0 || scanner.CheckContent([]byte(name)) != nil {
			continue
		}
		quoted, _ := json.Marshal(name)
		query := string(quoted)
		if len(query) > 256 || slices.Contains(queries, query) {
			continue
		}
		alreadyDelivered, filesChecked := false, false
		for _, kept := range delivered {
			if kept.To != r.To {
				continue
			}
			if kept.From.Ref == r.From.Ref || kept.From.QualifiedName == name {
				alreadyDelivered = true
				break
			}
			// The final authority check rechecks these exact captured files.
			files := []model.SourceRef{kept.From.SourceRef, kept.To.SourceRef, kept.Site}
			covers := func(source model.SourceRef) bool {
				source.Range = model.ByteRange{}
				return slices.ContainsFunc(files, func(file model.SourceRef) bool {
					file.Range = model.ByteRange{}
					return source == file
				})
			}
			filesChecked = filesChecked || covers(r.From.SourceRef) && covers(r.Site)
		}
		if alreadyDelivered || !filesChecked {
			continue
		}
		queries = append(queries, query)
		if len(queries) == 2 {
			break
		}
	}
	if len(queries) == 0 {
		return blocks
	}
	response.Coverage.Gaps = slices.Clone(response.Coverage.Gaps)
	response.Coverage.Gaps[gap].Reason += " For omitted callers, try mode=evidence, relation_focus=dependencies and one exact query: " + strings.Join(queries, ", ") + "."
	if hinted, err := encodeResponse(response); err == nil {
		return hinted
	}
	return blocks
}

package compose

import (
	"bytes"
	"context"
	"errors"
	"unicode/utf8"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/app"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/contextpack"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/model"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/search"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/store/sqlite/index"
)

const goLocateExcerptLimit = 24

// locateGoEvidence reuses the pinned scope and the same read authority used
// by locate. The Go question path deliberately does not guess package or kind
// filters from syntax ranges.
func (b *CoreBackend) locateGoEvidence(ctx context.Context, principal app.CorePrincipal, request model.LocateRequest,
	options app.CoreCallOptions, scope ScopeObservation, searchRequest search.Request) ([][]byte, error) {
	if scope.Binding.Profile == nil || request.Query == nil || request.Cursor != nil {
		return nil, app.ErrCoreInput
	}
	if request.Match == "question" && (len(request.Kinds) != 0 || request.Package != nil) {
		return nil, app.ErrCoreInput
	}
	member := scope.Vector.Members[0]
	searchRequest.ProfileID, searchRequest.GenerationID = member.ProfileID, member.GenerationID
	searchRequest.Mode, searchRequest.Query = "exact", *request.Query
	searchRequest.Limit = int(min(3, request.Limit))
	searchRequest.Kinds = request.Kinds
	if request.Path != nil {
		searchRequest.Path = *request.Path
	}
	if request.Package != nil {
		searchRequest.Package = *request.Package
	}
	searchRequest.AuthorizePath = func(ctx context.Context, worktree, name, digest string, epoch int64) error {
		if worktree != member.WorktreeID || digest != member.PolicyDigest || epoch != member.PolicyEpoch {
			return ErrScopeChanged
		}
		return b.Authority.boundPath(ctx, principal, scope.Binding.Policy, name)
	}
	if request.Match == "question" {
		options.MaxOutputBytes = min(options.MaxOutputBytes, 24<<10)
		blocks, err := b.locateGoQuestion(ctx, options, scope, searchRequest, "")
		if err != nil || blocks != nil {
			return blocks, err
		}
		// A question with no candidate sections still returns a valid response.
		response, err := locateResponse(options, scope.Vector, search.LocatePage{})
		if err != nil {
			return nil, err
		}
		appendGoLocateGap(&response, "GO_QUESTION_CANDIDATES", "No ranked source section matched the question in the scanned snapshot.")
		return encodeResponse(response)
	}
	options.MaxOutputBytes = min(options.MaxOutputBytes, 20<<10)
	return b.locateGoName(ctx, options, scope, searchRequest)
}

func (b *CoreBackend) locateGoName(ctx context.Context, options app.CoreCallOptions, scope ScopeObservation,
	request search.Request) ([][]byte, error) {
	member := scope.Vector.Members[0]
	result, err := b.Reader.Index.Search(ctx, request)
	if err != nil {
		return nil, coreStoreError(err)
	}
	if result.WorktreeID != member.WorktreeID || result.ProfileID != member.ProfileID ||
		result.IndexIncarnation != member.IndexIncarnation || result.GenerationID != member.GenerationID ||
		result.SnapshotDigest != member.SnapshotDigest {
		return nil, ErrScopeChanged
	}
	response, err := locateResponse(options, scope.Vector, search.LocatePage{Result: result})
	if err != nil {
		return nil, err
	}
	response.Coverage.ScopeDescription = "Numbered declarations from the captured Go snapshot."
	appendGoLocateGap(&response, "BOUNDED_EVIDENCE", "Source excerpts show selected declarations.")
	if result.Truncated {
		appendGoLocateGap(&response, "CANDIDATES_LIMITED", "Narrow the lookup by file or symbol kind.")
	}
	var snippets []model.LocatedExcerpt
	files := make(map[string]index.PublishedFile)
	for _, hit := range result.Symbols {
		if hit.Source == nil || hit.Symbol.Kind == "file" {
			continue
		}
		ref := *hit.Source
		file, exists := files[ref.Path]
		if !exists {
			file, err = b.Reader.Index.ReadPublishedFile(ctx, index.PublishedFileRequest{
				ProfileID: member.ProfileID, GenerationID: member.GenerationID, Path: ref.Path,
				AuthorizeGeneration: request.AuthorizeGeneration, AuthorizePath: request.AuthorizePath,
				Scanner: request.Scanner, MaxManifestBytes: request.MaxManifestBytes, MaxFileBytes: request.MaxFileBytes,
			})
			if err != nil {
				return nil, coreStoreError(err)
			}
			if file.IndexIncarnation != member.IndexIncarnation || file.SnapshotDigest != member.SnapshotDigest {
				return nil, ErrScopeChanged
			}
			files[ref.Path] = file
		}
		if file.ContentHash != ref.ContentHash {
			return nil, ErrScopeChanged
		}
		if !utf8.Valid(file.Bytes) {
			continue
		}
		bounds, line := numberedSourceLines(file.Bytes, ref.Range, 26)
		if line == 0 || bounds.StartByte == bounds.EndByte {
			continue
		}
		ref.Range = bounds
		snippets = append(snippets, model.LocatedExcerpt{SourceRef: ref, StartLine: line,
			Content: string(file.Bytes[bounds.StartByte:bounds.EndByte])})
	}
	return fitGoLocateExcerpts(response, snippets)
}

func appendGoLocateGap(response *model.Response, code, reason string) {
	response.Status = "partial"
	response.Coverage.Status = "partial"
	if len(response.Coverage.Gaps) < 64 {
		response.Coverage.Gaps = append(response.Coverage.Gaps, model.Gap{
			Code: code, Reason: reason, SourceRefs: []model.SourceRef{},
		})
	}
}

func (b *CoreBackend) locateGoQuestion(ctx context.Context, options app.CoreCallOptions, scope ScopeObservation,
	request search.Request, relationFocus string) ([][]byte, error) {
	member := scope.Vector.Members[0]
	query := search.NewGoQuestion(request.Query)
	if err := request.Scanner.CheckContent([]byte(request.Query)); err != nil {
		return nil, err
	}
	generation, files, limited, err := b.Reader.Index.ReadGoQuestionSources(ctx, index.PublishedFileRequest{
		ProfileID: member.ProfileID, GenerationID: member.GenerationID, Path: request.Path,
		AuthorizeGeneration: request.AuthorizeGeneration, AuthorizePath: request.AuthorizePath,
		Scanner: request.Scanner, MaxManifestBytes: request.MaxManifestBytes, MaxFileBytes: request.MaxFileBytes,
	}, query, min(2<<20, scope.Binding.Policy.MaxSourceBytes, b.limits.MaxSourceBytesPerSnapshot))
	if err != nil {
		return nil, coreStoreError(err)
	}
	if generation.Identity.Incarnation != member.IndexIncarnation || generation.SnapshotDigest != member.SnapshotDigest {
		return nil, ErrScopeChanged
	}
	sources := make([]search.GoQuestionFile, 0, len(files))
	byPath := make(map[string]index.PublishedFile, len(files))
	for _, file := range files {
		if utf8.Valid(file.Bytes) {
			sources = append(sources, search.GoQuestionFile{Path: file.Path, Bytes: file.Bytes})
			file.WorktreeID, file.IndexIncarnation = generation.Identity.WorktreeID, generation.Identity.Incarnation
			file.ProfileID, file.GenerationID, file.SnapshotDigest = generation.ProfileID, generation.GenerationID, generation.SnapshotDigest
			byPath[file.Path] = file
		}
	}
	sections, err := query.Sections(ctx, sources, goLocateExcerptLimit)
	if err != nil || len(sections) == 0 {
		return nil, err
	}
	var snippets []model.LocatedExcerpt
	result := search.Result{WorktreeID: generation.Identity.WorktreeID, IndexIncarnation: generation.Identity.Incarnation,
		ProfileID: generation.ProfileID, GenerationID: generation.GenerationID, SnapshotDigest: generation.SnapshotDigest}
	limit := min(locateEvidenceRootLimit, request.Limit)
	rootIDs := make(map[string]bool)
	rootPaths := make(map[string]bool)
	unproven := false
	for _, section := range sections {
		file := byPath[section.Path]
		bounds, line := numberedSourceLines(file.Bytes, section.Range, 56)
		if line == 0 || bounds.StartByte == bounds.EndByte {
			continue
		}
		ref := model.SourceRef{WorktreeID: member.WorktreeID, ProfileID: member.ProfileID, GenerationID: member.GenerationID,
			Path: file.Path, ContentHash: file.ContentHash, Range: bounds}
		snippets = append(snippets, model.LocatedExcerpt{SourceRef: ref, StartLine: line, Content: string(file.Bytes[bounds.StartByte:bounds.EndByte])})
		if relationFocus == "" {
			continue
		}
		hit, ok, err := b.resolveGoQuestionSymbol(ctx, request, section, file)
		if err != nil {
			return nil, coreStoreError(err)
		}
		if !ok {
			unproven = true
			continue
		}
		rootPaths[file.Path] = true
		if !rootIDs[hit.Symbol.SymbolID] {
			rootIDs[hit.Symbol.SymbolID] = true
			if len(result.Symbols) == limit {
				result.Truncated = true
			} else {
				result.Symbols = append(result.Symbols, hit)
			}
		}
	}
	if len(snippets) == 0 {
		return nil, nil
	}
	for _, snippet := range snippets {
		if len(result.Symbols)+len(result.Text) == limit {
			break
		}
		ref := snippet.SourceRef
		if !rootPaths[ref.Path] {
			rootPaths[ref.Path] = true
			result.Text = append(result.Text, search.TextHit{Path: ref.Path, ContentHash: ref.ContentHash, EvidenceKind: "text_match"})
		}
	}
	result.Ambiguous = len(result.Symbols) > 1 || result.Truncated
	response, err := locateResponse(options, scope.Vector, search.LocatePage{Result: result})
	if err != nil {
		return nil, err
	}
	response.Coverage.ScopeDescription = "Ranked, line-numbered Go declarations and statements from captured source."
	appendGoLocateGap(&response, "GO_QUESTION_CANDIDATES", "Lexical and syntax ranking returns source candidates, without proving full coverage.")
	if limited {
		appendGoLocateGap(&response, "GO_SOURCE_DISCOVERY_LIMIT", "The source scan was limited to a bounded part of the selected generation.")
	}
	if relationFocus != "" {
		if unproven {
			appendGoLocateGap(&response, "LOCATE_RELATION_UNPROVEN", "At least one ranked section could not be attributed to a unique indexed Go function or method.")
		}
		appendLocateRelationAmbiguity(&response, result)
		data := response.Data.(model.LocateData)
		data.Excerpts = snippets
		response.Data = data
		return b.locateRelations(ctx, model.LocateRequest{RelationFocus: relationFocus}, response, scope, request, result.Symbols)
	}
	return fitGoLocateExcerpts(response, snippets)
}

func (b *CoreBackend) resolveGoQuestionSymbol(ctx context.Context, request search.Request, section search.GoQuestionSection, file index.PublishedFile) (search.SymbolHit, bool, error) {
	if request.ProfileID != file.ProfileID || request.GenerationID != file.GenerationID ||
		section.Path != file.Path || request.Path != "" && request.Path != file.Path {
		return search.SymbolHit{}, false, ErrScopeChanged
	}
	span, owner := section.Range, section.Owner
	if owner == nil || owner.Kind != "function" && owner.Kind != "method" ||
		span.StartByte < owner.Declaration.StartByte || span.EndByte > owner.Declaration.EndByte ||
		span.EndByte <= span.StartByte || owner.Declaration.StartByte < 0 || owner.Declaration.EndByte > int64(len(file.Bytes)) {
		return search.SymbolHit{}, false, nil
	}
	ident := owner.Identifier
	if ident.StartByte < owner.Declaration.StartByte || ident.EndByte > owner.Declaration.EndByte ||
		ident.EndByte <= ident.StartByte || string(file.Bytes[ident.StartByte:ident.EndByte]) != owner.Name {
		return search.SymbolHit{}, false, nil
	}
	request.Mode, request.Query, request.Path, request.Qualified = "position", "", "", false
	request.Position = &model.PositionSelector{Kind: "source_position", Path: file.Path,
		ContentHash: file.ContentHash, ByteOffset: ident.StartByte}
	request.Kinds = []string{owner.Kind}
	// A declaration can have several indexed package variants. Examine
	// every match within the store limit before asserting a unique owner.
	request.Limit = 100
	result, err := b.Reader.Index.Search(ctx, request)
	if err != nil {
		return search.SymbolHit{}, false, err
	}
	if result.WorktreeID != file.WorktreeID || result.IndexIncarnation != file.IndexIncarnation ||
		result.ProfileID != file.ProfileID || result.GenerationID != file.GenerationID || result.SnapshotDigest != file.SnapshotDigest {
		return search.SymbolHit{}, false, ErrScopeChanged
	}
	if result.Truncated {
		return search.SymbolHit{}, false, nil
	}
	var match search.SymbolHit
	for _, hit := range result.Symbols {
		if ref := hit.Source; ref != nil && ref.Path == file.Path && ref.ContentHash == file.ContentHash &&
			ref.Range == ident && hit.Symbol.Kind == owner.Kind && hit.Symbol.Name == owner.Name {
			if match.Source != nil {
				return search.SymbolHit{}, false, nil
			}
			match = hit
		}
	}
	return match, match.Source != nil, nil
}

func fitGoLocateExcerpts(response model.Response, snippets []model.LocatedExcerpt) ([][]byte, error) {
	data := response.Data.(model.LocateData)
	for {
		data.Excerpts = snippets
		response.Data = data
		blocks, err := encodeResponse(response)
		if !errors.Is(err, contextpack.ErrBudgetTooSmall) || len(snippets) == 0 {
			return blocks, err
		}
		snippets = snippets[:len(snippets)-1]
	}
}

func numberedSourceLines(source []byte, span model.ByteRange, lines int) (model.ByteRange, int64) {
	if lines < 1 || span.StartByte < 0 || span.StartByte >= int64(len(source)) ||
		span.EndByte <= span.StartByte || span.EndByte > int64(len(source)) {
		return model.ByteRange{}, 0
	}
	start := bytes.LastIndexByte(source[:span.StartByte], '\n') + 1
	end := start
	for range lines {
		next := bytes.IndexByte(source[end:], '\n')
		if next < 0 {
			end = len(source)
			break
		}
		end += next + 1
		if end >= int(span.EndByte) {
			break
		}
	}
	end = min(end, start+1800)
	for end > start && end < len(source) && !utf8.RuneStart(source[end]) {
		end--
	}
	return model.ByteRange{StartByte: int64(start), EndByte: int64(end)}, int64(bytes.Count(source[:start], []byte{'\n'})) + 1
}

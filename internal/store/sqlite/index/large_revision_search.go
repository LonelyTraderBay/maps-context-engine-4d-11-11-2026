package index

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/model"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/policy"
)

type RevisionTextPosition struct {
	Path  string `json:"path"`
	Entry int64
	End   int64 `json:"end"`
}
type RevisionTextRequest struct {
	Query            string
	Limit, MaxChunks int
	After            *RevisionTextPosition
}
type RevisionTextHit struct {
	Path, SHA256 string
	Start, End   int64
}
type RevisionTextPage struct {
	Hits          []RevisionTextHit
	Next          *RevisionTextPosition
	BudgetReached bool
}

type revisionSearchFile struct {
	entry, size int64
	path, hash  string
}

const revisionMetadataBudget = 256

// Read the small document mapping without loading the original FTS content
// row. Older sealed databases retain the original virtual-table projection.
func (s *RevisionStage) revisionFTSFrom() string {
	if s.hasFTSDocs {
		return `FROM revision_stage_fts
CROSS JOIN revision_stage_fts_docs d ON d.document=revision_stage_fts.rowid
CROSS JOIN revision_stage_files f ON f.entry=d.entry`
	}
	return `FROM revision_stage_fts
CROSS JOIN revision_stage_files f ON f.entry=revision_stage_fts.entry`
}

func (s *RevisionStage) revisionFTSSelection() string {
	// CROSS JOIN keeps one posting-list scan. LIMIT bounds the ordered
	// candidates even when a term occurs throughout the revision.
	return "SELECT f.entry,f.path,f.byte_length,f.hash " + s.revisionFTSFrom() + `
WHERE revision_stage_fts MATCH ? AND f.exclusion IS NULL AND f.path>=?
AND (f.path>? OR f.byte_length>?) ORDER BY f.path LIMIT ?`
}

// SearchRevisionText enumerates exact original UTF-8 substrings. Its cursor
// normally came from the caller's authenticated generation-bound cursor.
func (s *RevisionStage) SearchRevisionText(ctx context.Context, input RevisionTextRequest) (RevisionTextPage, error) {
	if input.Query == "" || len(input.Query) > maxRevisionTextQueryBytes || !utf8.ValidString(input.Query) ||
		strings.IndexByte(input.Query, 0) >= 0 || input.Limit < 1 || input.Limit > 100 || input.MaxChunks < 1 || input.MaxChunks > 4096 {
		return RevisionTextPage{}, ErrInvalidStore
	}
	after := RevisionTextPosition{}
	if input.After != nil {
		after = *input.After
		if after.End < 0 || policy.CheckPath(after.Path) != nil {
			return RevisionTextPage{}, ErrInvalidStore
		}
	}
	result := RevisionTextPage{Hits: make([]RevisionTextHit, 0, input.Limit)}
	visited := 0
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		state, err := s.readCheckpoint(ctx, tx)
		if err != nil || !state.Complete {
			return errors.Join(ErrRevisionStageConflict, err)
		}
		selection := `
SELECT entry,path,byte_length,hash FROM revision_stage_files
WHERE exclusion IS NULL AND path>=? ORDER BY path LIMIT ?`
		params := []any{after.Path, revisionMetadataBudget + 1}
		fts := revisionRequiredToken(input.Query)
		var files []revisionSearchFile
		recordsSeen := 0
		if fts != "" && s.hasOrigins {
			bindings, err := revisionOriginBindings(ctx, tx)
			if err != nil {
				return err
			}
			if len(bindings) != 0 {
				var complete bool
				files, complete, err = s.revisionSparseOriginCandidates(ctx, tx, bindings, fts, after, state.CompletedFiles)
				if err != nil {
					return err
				}
				if !complete {
					fts = ""
				}
			}
		}
		if fts != "" {
			selection = s.revisionFTSSelection()
			params = []any{fts, after.Path, after.Path, after.End, revisionMetadataBudget + 1}
		}
		if files == nil {
			files, recordsSeen, err = revisionSearchRows(ctx, tx, state.CompletedFiles, selection, params...)
			if err != nil {
				return err
			}
		}
		for i, file := range files {
			if i == revisionMetadataBudget {
				result.Next = &RevisionTextPosition{Path: file.path, Entry: file.entry}
				result.BudgetReached = true
				return nil
			}
			lower := int64(0)
			if file.path == after.Path {
				lower = after.End
			}
			if lower > file.size {
				return ErrRevisionStageConflict
			}
			if lower == file.size {
				continue
			}
			if err := s.authorize(ctx, file.path); err != nil {
				return err
			}
			if err := s.scanSearchFile(ctx, tx, file, lower, input, &visited, &result); err != nil {
				return err
			}
			if err := s.authorize(ctx, file.path); err != nil {
				return err
			}
			if result.Next != nil {
				return nil
			}
		}
		if fts != "" && recordsSeen > revisionMetadataBudget {
			// More matching documents may exist even when several candidate
			// chunks were deduplicated to the same logical source file.
			last := files[len(files)-1]
			result.Next = &RevisionTextPosition{Path: last.path, Entry: last.entry, End: last.size}
			result.BudgetReached = true
		}
		return nil
	})
	if err != nil {
		return RevisionTextPage{}, err
	}
	return result, nil
}

func revisionSearchRows(ctx context.Context, tx *sql.Tx, completed int64, query string, params ...any) ([]revisionSearchFile, int, error) {
	rows, err := tx.QueryContext(ctx, query, params...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	files := make([]revisionSearchFile, 0, revisionMetadataBudget+1)
	count := 0
	for rows.Next() {
		count++
		var file revisionSearchFile
		if err := rows.Scan(&file.entry, &file.path, &file.size, &file.hash); err != nil {
			return nil, 0, err
		}
		if file.entry < 1 || file.entry > completed || file.size < 0 || !model.ValidDigest(file.hash) {
			return nil, 0, ErrRevisionStageConflict
		}
		if len(files) == 0 || files[len(files)-1].entry != file.entry {
			files = append(files, file)
		}
	}
	return files, count, errors.Join(rows.Err(), rows.Close())
}

const revisionSearchOriginBudget = 4

func revisionOriginBindings(ctx context.Context, tx *sql.Tx) ([]string, error) {
	rows, err := tx.QueryContext(ctx, "SELECT DISTINCT origin_binding FROM revision_stage_origins WHERE origin_binding IS NOT NULL LIMIT ?", revisionSearchOriginBudget+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	bindings := make([]string, 0, revisionSearchOriginBudget+1)
	for rows.Next() {
		var binding string
		if err := rows.Scan(&binding); err != nil {
			return nil, err
		}
		bindings = append(bindings, binding)
	}
	return bindings, errors.Join(rows.Err(), rows.Close())
}

// Match against the authenticated physical FTS rows, then resolve their paths
// through current membership. A dense query falls back to ordinary paging so
// aliases or results in other owners are never skipped.
func (s *RevisionStage) revisionSparseOriginCandidates(ctx context.Context, tx *sql.Tx, bindings []string, terms string,
	after RevisionTextPosition, completed int64) ([]revisionSearchFile, bool, error) {
	if len(bindings) > revisionSearchOriginBudget {
		return nil, false, nil
	}
	files, count, err := revisionSearchRows(ctx, tx, completed, s.revisionFTSSelection(), terms, after.Path, after.Path, after.End, revisionMetadataBudget+1)
	if err != nil || count > revisionMetadataBudget {
		return nil, false, err
	}
	for _, binding := range bindings {
		var paths []string
		err := s.withSourceOrigin(ctx, RevisionSourceOrigin{Binding: binding}, func(base *RevisionStage) error {
			return base.transaction(ctx, func(db *sql.Tx) error {
				rows, err := db.QueryContext(ctx, "SELECT f.path "+base.revisionFTSFrom()+
					" WHERE revision_stage_fts MATCH ? AND f.exclusion IS NULL LIMIT ?", terms, revisionMetadataBudget+1)
				if err != nil {
					return err
				}
				defer rows.Close()
				for rows.Next() {
					var path string
					if err := rows.Scan(&path); err != nil {
						return err
					}
					paths = append(paths, path)
				}
				return errors.Join(rows.Err(), rows.Close())
			})
		})
		if err != nil || len(paths) > revisionMetadataBudget {
			return nil, false, err
		}
		if len(paths) == 0 {
			continue
		}
		params := []any{binding}
		for _, path := range paths {
			params = append(params, path)
		}
		params = append(params, after.Path, after.Path, after.End, revisionMetadataBudget+1)
		text := `
SELECT f.entry,f.path,f.byte_length,f.hash FROM revision_stage_origins o JOIN revision_stage_files f ON f.entry=o.entry
WHERE o.origin_binding=? AND o.origin_path IN (` + strings.Repeat("?,", len(paths)-1) + `?)
AND f.exclusion IS NULL AND f.path>=? AND (f.path>? OR f.byte_length>?) ORDER BY f.path LIMIT ?`
		aliases, _, err := revisionSearchRows(ctx, tx, completed, text, params...)
		if err != nil || len(files)+len(aliases) > revisionMetadataBudget {
			return nil, false, err
		}
		files = append(files, aliases...)
	}
	slices.SortFunc(files, func(a, b revisionSearchFile) int { return strings.Compare(a.path, b.path) })
	return files, true, nil
}

// An ASCII separator inside the query guarantees the start of the next
// unicode61 token. If the query also includes its ending separator the term
// is exact, otherwise the token may continue and requires a prefix match.
// The capture overlap includes the entire query at a chunk boundary.
func revisionRequiredToken(query string) string {
	var word string
	exact := false
	for i := 0; i < len(query); {
		if !revisionASCIIToken(query[i]) {
			i++
			continue
		}
		start := i
		for i < len(query) && revisionASCIIToken(query[i]) {
			i++
		}
		if start == 0 || query[start-1] >= utf8.RuneSelf || i-start < 3 {
			continue
		}
		closed := i < len(query) && query[i] < utf8.RuneSelf
		if i-start > len(word) || i-start == len(word) && closed && !exact {
			word, exact = query[start:i], closed
		}
	}
	if word == "" {
		return ""
	}
	if !exact {
		return "\"" + word + "\"*"
	}
	return "\"" + word + "\""
}

func revisionASCIIToken(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

func (s *RevisionStage) scanSearchFile(ctx context.Context, tx *sql.Tx, file revisionSearchFile, lower int64, input RevisionTextRequest,
	visited *int, result *RevisionTextPage) error {
	origin, err := s.sourceOrigin(ctx, tx, file.entry)
	if err != nil {
		return err
	}
	if origin == nil {
		return scanRevisionTextFile(ctx, tx, file, file.entry, lower, input, visited, result)
	}
	return s.withSourceOrigin(ctx, *origin, func(base *RevisionStage) error {
		return base.transaction(ctx, func(source *sql.Tx) error {
			entry, err := base.verifiedOriginEntry(ctx, source, origin.Path, file.hash, file.size)
			if err != nil {
				return err
			}
			if err := scanRevisionTextFile(ctx, source, file, entry, lower, input, visited, result); err != nil {
				return err
			}
			return base.authorize(ctx, origin.Path)
		})
	})
}

func scanRevisionTextFile(ctx context.Context, tx *sql.Tx, file revisionSearchFile, physical, lower int64, input RevisionTextRequest,
	visited *int, result *RevisionTextPage) error {
	needle := []byte(input.Query)
	rewind := max(0, lower-int64(len(needle)-1))
	var first int64
	if err := tx.QueryRowContext(ctx, `
SELECT offset FROM revision_stage_chunks WHERE entry=? AND offset<=? ORDER BY offset DESC LIMIT 1`, physical, rewind).Scan(&first); err != nil {
		return errors.Join(ErrRevisionStageConflict, err)
	}
	rows, err := tx.QueryContext(ctx, `
SELECT offset,body,sha256 FROM revision_stage_chunks WHERE entry=? AND offset>=? ORDER BY offset`, physical, first)
	if err != nil {
		return err
	}
	defer rows.Close()
	nearest := first
	window := make([]byte, 0, len(needle)-1)
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return err
		}
		var offset int64
		var body []byte
		var digest string
		if err := rows.Scan(&offset, &body, &digest); err != nil {
			return err
		}
		if offset != nearest || offset > file.size || len(body) == 0 || len(body) > maxRevisionChunkBytes || int64(len(body)) > file.size-offset {
			return ErrRevisionStageConflict
		}
		sum := sha256.Sum256(body)
		if hex.EncodeToString(sum[:]) != digest {
			return ErrRevisionStageConflict
		}
		end := offset + int64(len(body))
		if end > lower {
			*visited++
		}
		base := offset - int64(len(window))
		window = append(window, body...)
		cursor := int(max(0, lower-base-int64(len(needle))+1))
		for cursor < len(window) {
			at := bytes.Index(window[cursor:], needle)
			if at < 0 {
				break
			}
			start := base + int64(cursor+at)
			finish := start + int64(len(needle))
			result.Hits = append(result.Hits, RevisionTextHit{file.path, file.hash, start, finish})
			if len(result.Hits) == input.Limit {
				result.Next = &RevisionTextPosition{Path: file.path, Entry: file.entry, End: finish}
				return nil
			}
			cursor += at + 1
		}
		lower = max(lower, end)
		if *visited >= input.MaxChunks {
			result.Next = &RevisionTextPosition{Path: file.path, Entry: file.entry, End: lower}
			result.BudgetReached = true
			return nil
		}
		keep := min(len(window), len(needle)-1)
		copy(window[:keep], window[len(window)-keep:])
		window = window[:keep]
		nearest = end
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if nearest != file.size {
		return ErrRevisionStageConflict
	}
	return nil
}

func (s *RevisionStage) RevisionTextPosition(ctx context.Context, entry, end int64) (position RevisionTextPosition, resultErr error) {
	if entry < 1 || end < 0 {
		return position, ErrInvalidStore
	}
	resultErr = s.transaction(ctx, func(tx *sql.Tx) error {
		var size int64
		err := tx.QueryRowContext(ctx, "SELECT path,byte_length FROM revision_stage_files WHERE entry=? AND exclusion IS NULL", entry).Scan(&position.Path, &size)
		if err != nil || end > size {
			return errors.Join(ErrRevisionStageConflict, err)
		}
		return s.authorize(ctx, position.Path)
	})
	if resultErr != nil {
		return RevisionTextPosition{}, resultErr
	}
	position.Entry, position.End = entry, end
	return position, nil
}

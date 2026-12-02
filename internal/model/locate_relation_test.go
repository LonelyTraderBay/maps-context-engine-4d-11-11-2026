package model

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
)

func TestLocateRelationContract(t *testing.T) {
	schemaBytes, err := os.ReadFile("../../contracts/mce4d.v1.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema jsonschema.Schema
	if err := json.Unmarshal(schemaBytes, &schema); err != nil {
		t.Fatal(err)
	}
	resolve := func(definition string) *jsonschema.Resolved {
		t.Helper()
		target := schema
		target.Ref = "#/$defs/" + definition
		resolved, err := target.Resolve(nil)
		if err != nil {
			t.Fatal(err)
		}
		return resolved
	}
	checkSchema := func(t *testing.T, schema *jsonschema.Resolved, input string, want bool) {
		t.Helper()
		var value any
		if err := json.Unmarshal([]byte(input), &value); err != nil {
			t.Fatal(err)
		}
		if err := schema.Validate(value); (err == nil) != want {
			t.Errorf("schema acceptance = %v, want %v: %v", err == nil, want, err)
		}
	}

	t.Run("request", func(t *testing.T) {
		schema := resolve("LocateRequest")
		for _, tc := range []struct {
			name, input, wantFocus string
			valid                  bool
		}{
			{"legacy", `{"mode":"evidence","query":"pollWorkspace"}`, "", true},
			{"exact callers", `{"mode":"evidence","query":"pollWorkspace","relation_focus":"callers"}`, "callers", true},
			{"question dependencies", `{"mode":"evidence","query":"what does pollWorkspace call","match":"question","relation_focus":"dependencies"}`, "dependencies", true},
			{"unknown", `{"mode":"evidence","query":"pollWorkspace","relation_focus":"incoming"}`, "", false},
			{"null", `{"mode":"evidence","query":"pollWorkspace","relation_focus":null}`, "", false},
			{"empty", `{"mode":"evidence","query":"pollWorkspace","relation_focus":""}`, "", false},
			{"symbol mode", `{"mode":"symbol","query":"pollWorkspace","relation_focus":"callers"}`, "", false},
			{"default mode", `{"query":"pollWorkspace","relation_focus":"callers"}`, "", false},
			{"route focus", `{"mode":"evidence","query":"pollWorkspace","focus":"route","relation_focus":"callers"}`, "", false},
			{"missing query", `{"mode":"evidence","relation_focus":"callers"}`, "", false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				checkSchema(t, schema, tc.input, tc.valid)
				request, err := DecodeLocateRequestJSON([]byte(tc.input), 16384)
				if (err == nil) != tc.valid {
					t.Fatalf("decoder acceptance = %v, want %v: %v", err == nil, tc.valid, err)
				}
				if tc.valid {
					raw, err := json.Marshal(request)
					if err != nil {
						t.Fatal(err)
					}
					if tc.wantFocus == "" {
						if bytes.Contains(raw, []byte(`"relation_focus"`)) {
							t.Errorf("legacy request contains relation_focus: %s", raw)
						}
					} else if !bytes.Contains(raw, []byte(`"relation_focus":"`+tc.wantFocus+`"`)) {
						t.Errorf("decoded request lost relation_focus: %s", raw)
					}
				}
			})
		}
	})

	t.Run("response", func(t *testing.T) {
		id := "01234567-89ab-cdef-0123-456789abcdef"
		otherID := "11234567-89ab-cdef-0123-456789abcdef"
		hash := strings.Repeat("a", 64)
		otherHash := strings.Repeat("b", 64)
		ref := fmt.Sprintf(`{"kind":"symbol","worktree_id":"%s","profile_id":"%s","generation_id":"%s","symbol_id":"s"}`, id, hash, id)
		source := fmt.Sprintf(`{"worktree_id":"%s","profile_id":"%s","generation_id":"%s","path":"src/state.ts","content_hash":"%s","range":{"start_byte":10,"end_byte":13}}`, id, hash, id, hash)
		legacy := fmt.Sprintf(`{"operation":"locate","candidates":[{"ref":%s,"name":"s","qualified_name":"pkg.s","source_refs":[],"evidence_refs":[]}]}`, ref)
		from := fmt.Sprintf(`{"ref":%s,"qualified_name":"pkg.s","source_ref":%s}`, ref, source)
		to := strings.ReplaceAll(from, `"s"`, `"t"`)
		to = strings.ReplaceAll(to, `"pkg.s"`, `"pkg.t"`)
		site := strings.Replace(source, `"start_byte":10`, `"start_byte":11`, 1)
		relation := fmt.Sprintf(`{"from":%s,"to":%s,"kind":"CALLS_DIRECT","evidence_kind":"syntax_exact","site":%s,"excerpt_index":0}`, from, to, site)
		withRelations := func(relations string) string {
			return fmt.Sprintf(`%s,"excerpts":[{"source_ref":%s,"start_line":3,"content":"có"}],"relations":%s}`, strings.TrimSuffix(legacy, "}"), source, relations)
		}
		withRelation := func(relation string) string { return withRelations("[" + relation + "]") }
		changeSite := func(old, new string) string {
			return withRelation(strings.Replace(relation, site, strings.Replace(site, old, new, 1), 1))
		}
		withoutExcerpts := func(relations string) string {
			return strings.TrimSuffix(legacy, "}") + `,"relations":` + relations + "}"
		}
		schema := resolve("LocateData")
		for _, tc := range []struct {
			name, endpoint, ref string
		}{
			{"from symbol", from, ref},
			{"from declaration", from, source},
			{"to symbol", to, strings.Replace(ref, `"s"`, `"t"`, 1)},
			{"to declaration", to, source},
		} {
			for _, mismatch := range []struct {
				field, value, other string
			}{
				{"worktree_id", id, otherID},
				{"profile_id", hash, otherHash},
				{"generation_id", id, otherID},
			} {
				t.Run(tc.name+" mismatched "+mismatch.field, func(t *testing.T) {
					old := fmt.Sprintf(`"%s":"%s"`, mismatch.field, mismatch.value)
					new := fmt.Sprintf(`"%s":"%s"`, mismatch.field, mismatch.other)
					changed := strings.Replace(tc.ref, old, new, 1)
					endpoint := strings.Replace(tc.endpoint, tc.ref, changed, 1)
					input := withRelation(strings.Replace(relation, tc.endpoint, endpoint, 1))
					checkSchema(t, schema, input, true)
					if _, err := DecodeLocateDataJSON([]byte(input), 16384); err == nil {
						t.Fatal("decoder accepted a relation endpoint outside the site scope")
					}
				})
			}
		}
		for _, tc := range []struct {
			name, input                string
			schemaValid, semanticValid bool
			wantCount                  int
		}{
			{"legacy", legacy, true, true, 0},
			{"empty relations without excerpts", withoutExcerpts("[]"), true, true, 0},
			{"nonempty relations without excerpts", withoutExcerpts("[" + relation + "]"), false, false, 0},
			{"direct", withRelation(relation), true, true, 1},
			{"interface", withRelation(strings.NewReplacer("CALLS_DIRECT", "CALLS_INTERFACE", "syntax_exact", "type_resolved").Replace(relation)), true, true, 1},
			{"reference", withRelation(strings.NewReplacer("CALLS_DIRECT", "REFERS_TO", "syntax_exact", "type_possible").Replace(relation)), true, true, 1},
			{"four", withRelations("[" + strings.Repeat(relation+",", 3) + relation + "]"), true, true, 4},
			{"five", withRelations("[" + strings.Repeat(relation+",", 4) + relation + "]"), false, false, 0},
			{"index missing", withRelation(strings.Replace(relation, `,"excerpt_index":0`, "", 1)), false, false, 0},
			{"index negative", withRelation(strings.Replace(relation, `"excerpt_index":0`, `"excerpt_index":-1`, 1)), false, false, 0},
			{"index outside array", withRelation(strings.Replace(relation, `"excerpt_index":0`, `"excerpt_index":1`, 1)), true, false, 0},
			{"site path", changeSite("src/state.ts", "src/other.ts"), true, false, 0},
			{"site hash", changeSite(`"content_hash":"`+hash, `"content_hash":"`+otherHash), true, false, 0},
			{"site worktree", changeSite(`"worktree_id":"`+id, `"worktree_id":"`+otherID), true, false, 0},
			{"site profile", changeSite(`"profile_id":"`+hash, `"profile_id":"`+otherHash), true, false, 0},
			{"site generation", changeSite(`"generation_id":"`+id, `"generation_id":"`+otherID), true, false, 0},
			{"site starts before excerpt", changeSite(`"start_byte":11`, `"start_byte":9`), true, false, 0},
			{"site ends after excerpt", changeSite(`"end_byte":13`, `"end_byte":14`), true, false, 0},
			{"non-symbol endpoint", withRelation(strings.Replace(relation, ref, strings.NewReplacer(`"kind":"symbol"`, `"kind":"entity"`, `"symbol_id"`, `"entity_id"`).Replace(ref), 1)), false, false, 0},
			{"unknown kind", withRelation(strings.Replace(relation, "CALLS_DIRECT", "FLOWS_TO", 1)), false, false, 0},
			{"unknown evidence kind", withRelation(strings.Replace(relation, "syntax_exact", "guess", 1)), false, false, 0},
		} {
			t.Run(tc.name, func(t *testing.T) {
				checkSchema(t, schema, tc.input, tc.schemaValid)
				data, err := DecodeLocateDataJSON([]byte(tc.input), 16384)
				if (err == nil) != tc.semanticValid {
					t.Fatalf("decoder acceptance = %v, want %v: %v", err == nil, tc.semanticValid, err)
				}
				if tc.semanticValid {
					raw, err := json.Marshal(data)
					if err != nil {
						t.Fatal(err)
					}
					if tc.wantCount == 0 {
						if bytes.Contains(raw, []byte(`"relations"`)) {
							t.Errorf("legacy data contains relations: %s", raw)
						}
					} else {
						var got struct {
							Relations []json.RawMessage `json:"relations"`
						}
						if err := json.Unmarshal(raw, &got); err != nil || len(got.Relations) != tc.wantCount {
							t.Errorf("decoded response lost relation evidence: %s (%v)", raw, err)
						}
					}
				}
			})
		}
	})
}

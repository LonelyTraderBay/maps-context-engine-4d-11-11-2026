package contract

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/model"
	"github.com/google/jsonschema-go/jsonschema"
)

func TestProfileAndPolicyAgainstSchema(t *testing.T) {
	data, err := os.ReadFile("../../contracts/mce4d.v1.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	h := strings.Repeat("a", 64)
	profile := fmt.Sprintf(`{"schema_version":1,"language":"go","goos":"linux","goarch":"amd64","build_tags":[],"cgo_enabled":false,"tests_enabled":true,"module_roots":["."],"toolchain_digest":"%s","provider_digest":"%s","module_mode":"readonly","analysis_mode":"syntax","dependency_roots":[]}`, h, h)
	powershell := fmt.Sprintf(`{"schema_version":1,"language":"powershell","powershell_version":"7.6.9","executable_digest":"%s","parser_digest":"%s","provider_digest":"%s","analysis_mode":"syntax"}`, h, h, h)
	dart := fmt.Sprintf(`{"schema_version":1,"language":"dart","sdk_version":"3.13.2","sdk_digest":"%s","provider_digest":"%s","packages":[{"name":"app","library_root":"app/lib","language_version":"3.11"}]}`, h, h)
	policy := fmt.Sprintf(`{"schema_version":1,"allowed_roots":["/a"],"denied_globs":[],"trusted_rule_paths":[],"dependency_roots":[],"allowed_executables":[{"path":"/tool","sha256":"%s"}],"allow_target_execution":false,"allow_runtime_download":false,"max_file_bytes":100,"max_source_bytes":1000,"max_output_bytes":4096,"secret_rules_version":"v1"}`, h)
	for _, tc := range []struct{ definition, raw string }{{"EffectiveProfile", profile}, {"EffectiveProfile", powershell}, {"EffectiveProfile", dart}, {"PolicyConfig", policy}} {
		var schema jsonschema.Schema
		if err := json.Unmarshal(data, &schema); err != nil {
			t.Fatal(err)
		}
		schema.Ref = "#/$defs/" + tc.definition
		resolved, err := schema.Resolve(nil)
		if err != nil {
			t.Fatal(err)
		}
		var v any
		if err := json.Unmarshal([]byte(tc.raw), &v); err != nil {
			t.Fatal(err)
		}
		if err := resolved.Validate(v); err != nil {
			t.Fatal(err)
		}
		if tc.definition == "EffectiveProfile" {
			decoded, err := model.DecodeEffectiveProfileJSON([]byte(tc.raw), 16384)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := decoded.(*model.PowerShellProfile); ok {
				for _, bad := range []string{
					strings.Replace(tc.raw, `"syntax"`, `"typed_when_available"`, 1),
					strings.Replace(tc.raw, `"7.6.9"`, `"7x6x9"`, 1),
					strings.TrimSuffix(tc.raw, "}") + `,"allow_module_imports":true}`,
				} {
					if _, err := model.DecodeEffectiveProfileJSON([]byte(bad), 16384); err == nil {
						t.Fatal("invalid PowerShell profile accepted by model")
					}
					if err := json.Unmarshal([]byte(bad), &v); err != nil || resolved.Validate(v) == nil {
						t.Fatal("invalid PowerShell profile accepted by schema")
					}
				}
			}
			if _, ok := decoded.(*model.DartProfile); ok {
				for _, bad := range []string{
					strings.Replace(tc.raw, `"3.13.2"`, `"3.12.0"`, 1),
					strings.Replace(tc.raw, `"library_root":`, `"plugins":[],"library_root":`, 1),
					strings.Replace(tc.raw, `"3.11"`, `"3x11"`, 1),
				} {
					if _, err := model.DecodeEffectiveProfileJSON([]byte(bad), 16384); err == nil {
						t.Fatal("invalid Dart profile accepted by model")
					}
					if err := json.Unmarshal([]byte(bad), &v); err != nil || resolved.Validate(v) == nil {
						t.Fatal("invalid Dart profile accepted by schema")
					}
				}
			}
		} else {
			if _, err := model.DecodePolicyConfigJSON([]byte(tc.raw), 16384); err != nil {
				t.Fatal(err)
			}
		}
	}
}

package integration

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/model"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/paths"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/policy"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/store/sqlite"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/store/sqlite/index"
	dartprovider "github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/packages/dart-provider"
)

const dartVittradeLib = "flutter_app/tool/vittrade_lints/lib"

func TestWindowsPackagedDartSemantics(t *testing.T) {
	material, input, git := os.Getenv("MCE4D_XL09_TOOL"), os.Getenv("MCE4D_XL04_CLI_COPY"), os.Getenv("MCE4D_XL04_GIT")
	if material == "" || input == "" || git == "" {
		t.Skip("requires the offline Dart worker, approved Git, and isolated XL00 copy")
	}
	if !filepath.IsAbs(material) || !filepath.IsAbs(input) || !filepath.IsAbs(git) || filepath.Base(input) != "repo" ||
		!strings.HasPrefix(filepath.Base(filepath.Dir(input)), "20261125-xl00-") {
		t.Fatal("expected an absolute path to the isolated Vittrade copy")
	}
	copyRoot := filepath.Join(t.TempDir(), "dart-vittrade-copy")
	runGit := func(args ...string) []byte {
		t.Helper()
		cmd := exec.Command(git, append([]string{"--no-optional-locks", "--no-replace-objects", "--no-lazy-fetch",
			"-c", "core.longpaths=true", "-c", "core.hooksPath=NUL"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_COUNT=0", "GIT_TERMINAL_PROMPT=0")
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("fixture Git %v: %v", args, err)
		}
		return out
	}
	runGit("clone", "--local", "--no-hardlinks", "--no-checkout", "--", input, copyRoot)
	if tip := strings.TrimSpace(string(runGit("-C", copyRoot, "rev-parse", "HEAD"))); tip != scaleRevisionBase {
		t.Fatal("unexpected copy revision")
	}
	objects := string(runGit("-C", copyRoot, "ls-tree", "-r", "--name-only", scaleRevisionBase, "--", dartVittradeLib))
	actual := map[string]string{}
	for _, name := range strings.Fields(objects) {
		if !strings.HasPrefix(name, dartVittradeLib+"/") || !strings.HasSuffix(name, ".dart") || model.ValidateRelativePath(name, false) != nil {
			t.Fatal("unexpected Vittrade Dart input")
		}
		actual[name] = string(runGit("-C", copyRoot, "show", scaleRevisionBase+":"+name))
		writeDartFixture(t, copyRoot, name, actual[name])
	}
	if len(actual) != 2 {
		t.Fatal("Vittrade lints scope changed")
	}
	testWindowsPackagedProfile(t, func(ctx context.Context, f windowsRevisionFixture) {
		t.Setenv("MCE4D_WINDOWS_ROLE_IPC", "1")
		home := installWindowsProviderFixture(t, material, f.root, "dart")
		tool, err := paths.OpenRoot(home)
		if err != nil {
			t.Fatal(err)
		}
		worker, sdk, hashErr := dartprovider.InstallationDigests(ctx, tool)
		if err := errors.Join(hashErr, tool.Close()); err != nil {
			t.Fatal(err)
		}
		t.Logf("Dart SDK 3.13.2 analyzer 10.2.0 worker=%s sdk_material=%s", worker, sdk)
		configure := func(worktree, root string, packages []model.DartPackage) string {
			t.Helper()
			p := model.DartProfile{SchemaVersion: 1, Language: "dart", SDKVersion: "3.13.2", SDKDigest: sdk, ProviderDigest: worker, Packages: packages}
			request := model.ProfileAdminRequest{WorktreeID: worktree, ProfileName: "dart", Profile: &p}
			var registration struct{ Data model.ProfileAdminData }
			out := runDartCLI(t, ctx, f, 0, request, "profile", "set", "--worktree-id", worktree, "--input-json", "-")
			if err := json.Unmarshal(out, &registration); err != nil || !model.ValidDigest(registration.Data.ProfileID) {
				t.Fatalf("invalid Dart profile response: %v %s", err, out)
			}
			policy := model.PolicyAdminRequest{WorktreeID: worktree, ExpectedEpoch: 1, Policy: model.PolicyConfig{
				SchemaVersion: 1, AllowedRoots: []string{root}, DeniedGlobs: []string{}, DependencyRoots: []string{},
				TrustedRulePaths: []string{}, AllowedExecutables: []model.AllowedExecutable{
					{Path: filepath.Join(home, dartprovider.Executable), SHA256: worker},
				}, MaxFileBytes: 1 << 20, MaxSourceBytes: 16 << 20, MaxOutputBytes: 24576, SecretRulesVersion: "builtin-v1",
			}}
			runDartCLI(t, ctx, f, 0, policy, "policy", "set", "--input-json", "-")
			return registration.Data.ProfileID
		}
		binding := f.copies[0]
		vittradeProfile := configure(binding.worktree, copyRoot, []model.DartPackage{
			{Name: "vittrade_lints", LibraryRoot: dartVittradeLib, LanguageVersion: "3.11"},
		})
		graph, _ := buildDartFacts(t, ctx, f, binding.worktree, vittradeProfile, false)
		var checked int
		for path, body := range actual {
			file, ok := graph.Snapshot.File(path)
			if !ok || !bytes.Equal(file.Bytes(), []byte(body)) {
				t.Fatalf("Vittrade capture differed from %s:%s", scaleRevisionBase, path)
			}
			checked += len(body)
		}
		if len(graph.Packages) != 1 || len(graph.Symbols) < 4 || len(graph.Relations) == 0 ||
			!dartGraphGap(graph, "DART_DEPENDENCY_UNRESOLVED") {
			t.Fatalf("Vittrade bounded Dart closure lacked local facts or external dependency coverage")
		}
		t.Logf("Vittrade scoped Dart: commit=%s source_files=%d bytes=%d symbols=%d relations=%d diagnostics=%d",
			scaleRevisionBase, len(actual), checked, len(graph.Symbols), len(graph.Relations), len(graph.Diagnostics))

		synthetic := map[string]string{
			"common/lib/api.dart":        "export 'src/shared.dart';\n",
			"common/lib/src/shared.dart": "import 'cycle.dart';\npart 'part.dart';\nint defined(int n) => next(n) + fromPart();\n",
			"common/lib/src/cycle.dart":  "import 'shared.dart';\nint next(int n) => n < 0 ? defined(0) : n;\n",
			"common/lib/src/part.dart":   "part of 'shared.dart';\nint fromPart() => next(1);\n",
			"client/lib/client.dart":     "import 'package:common/api.dart' as api;\nimport 'default.dart' if (dart.library.io) 'native.dart' as impl;\n// 🗺 Tiếng Việt\nint defined(int n) => n;\nint client() => api.defined(1) + defined(2) + impl.platformValue();\n",
			"client/lib/default.dart":    "int platformValue() => 1;\n",
			"client/lib/native.dart":     "int platformValue() => 2;\n",
		}
		for name, body := range synthetic {
			writeDartFixture(t, f.target, name, body)
		}
		profile := configure(f.worktree, f.target, []model.DartPackage{
			{Name: "client", LibraryRoot: "client/lib", LanguageVersion: "3.9"},
			{Name: "common", LibraryRoot: "common/lib", LanguageVersion: "3.9"},
		})
		initial, first := buildDartFacts(t, ctx, f, f.worktree, profile, false)
		client := synthetic["client/lib/client.dart"]
		crossOffset := strings.Index(client, "api.defined") + len("api.")
		localOffset := strings.Index(client, "+ defined") + len("+ ")
		if !hasDartEdge(initial, "client/lib/client.dart", "common/lib/src/shared.dart", "REFERS_TO", "reference", crossOffset) ||
			!hasDartEdge(initial, "client/lib/client.dart", "client/lib/client.dart", "REFERS_TO", "reference", localOffset) ||
			!hasDartEdge(initial, "common/lib/api.dart", "common/lib/src/shared.dart", "IMPORTS", "export", len("export ")) ||
			!hasDartEdge(initial, "common/lib/src/shared.dart", "common/lib/src/part.dart", "IMPORTS", "part", len("import 'cycle.dart';\npart ")) ||
			!hasDartEdge(initial, "common/lib/src/part.dart", "common/lib/src/cycle.dart", "REFERS_TO", "reference", len("part of 'shared.dart';\nint fromPart() => ")) {
			t.Fatalf("Dart edge oracle failed: %d symbols %d relations", len(initial.Symbols), len(initial.Relations))
		}
		workerPath := filepath.Join(home, dartprovider.Executable)
		heldWorker := filepath.Join(filepath.Dir(home), "dart-worker-held.exe")
		if err := os.Rename(workerPath, heldWorker); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := os.Stat(heldWorker); err == nil {
				_ = os.Rename(heldWorker, workerPath)
			}
		})
		if _, unchanged := buildDartFacts(t, ctx, f, f.worktree, profile, false); unchanged != first {
			t.Fatal("no-op Dart closure changed generation or relaunched the provider")
		}
		runDartCLI(t, ctx, f, 3, nil, "index", "--worktree-id", f.worktree, "--profile-id", profile, "--full")
		if err := os.Rename(heldWorker, workerPath); err != nil {
			t.Fatal(err)
		}
		writeDartFixture(t, f.target, "common/lib/src/shared.dart",
			"import 'cycle.dart';\npart 'part.dart';\nint replacement(String value) => next(value.length);\n")
		writeDartFixture(t, f.target, "client/lib/default.dart", "String platformValue() => 'changed dependency';\n")
		delta, second := buildDartFacts(t, ctx, f, f.worktree, profile, false)
		cold, third := buildDartFacts(t, ctx, f, f.worktree, profile, true)
		if first == second || second == third ||
			hasDartEdge(delta, "client/lib/client.dart", "common/lib/src/shared.dart", "REFERS_TO", "reference", crossOffset) ||
			!reflect.DeepEqual(delta.Packages, cold.Packages) || !reflect.DeepEqual(delta.Symbols, cold.Symbols) ||
			!reflect.DeepEqual(delta.Relations, cold.Relations) || !reflect.DeepEqual(delta.Diagnostics, cold.Diagnostics) {
			t.Fatal("Dart update retained old symbol facts or disagreed with clean rebuild")
		}
		t.Logf("Dart synthetic closure: files=%d initial_symbols=%d initial_relations=%d changed_symbols=%d changed_relations=%d all facts equal cold rebuild",
			len(synthetic), len(initial.Symbols), len(initial.Relations), len(delta.Symbols), len(delta.Relations))
	}, copyRoot)
}

func writeDartFixture(t *testing.T, root, name, body string) {
	t.Helper()
	target := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func runDartCLI(t *testing.T, ctx context.Context, f windowsRevisionFixture, code int, body any, args ...string) []byte {
	t.Helper()
	cmd := exec.CommandContext(ctx, filepath.Join(f.bin, "mce4d.exe"), args...)
	cmd.Env = append(os.Environ(), "MCE4D_HOME="+f.root, "MCE4D_WINDOWS_ROLE_IPC=1")
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		cmd.Stdin = bytes.NewReader(raw)
	}
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if code == 0 && err == nil || errors.As(err, &exit) && exit.ExitCode() == code {
		return out
	}
	t.Fatalf("Dart fixture CLI %v expected exit %d: %v %s", args, code, err, out)
	return nil
}

func buildDartFacts(t *testing.T, ctx context.Context, f windowsRevisionFixture, worktree, profile string, full bool) (*index.PublishedGraph, string) {
	t.Helper()
	scope := []string{"--worktree-id", worktree, "--profile-id", profile}
	args := append([]string{"index"}, scope...)
	if full {
		args = append(args, "--full")
	}
	if out := runDartCLI(t, ctx, f, 0, nil, args...); !bytes.Contains(out, []byte(dartprovider.ProviderID+" partial")) {
		t.Fatalf("Dart provider status missing: %s", out)
	}
	raw := runDartCLI(t, ctx, f, 0, map[string]any{}, append(scope, "query", "status", "--input-json", "-")...)
	status, err := model.DecodeResponseJSON(raw, 131072, 4, "status", false)
	if err != nil || status.Scope == nil || len(status.Scope.Members) != 1 {
		t.Fatalf("Dart status unavailable: %v %s", err, raw)
	}
	pools, err := sqlite.OpenWindowsScopedPools(ctx, f.root, worktree, profile)
	if err != nil {
		t.Fatal(err)
	}
	defer pools.Close()
	scanner, err := policy.NewScanner(1 << 20)
	if err != nil {
		t.Fatal(err)
	}
	member := status.Scope.Members[0]
	graph, err := pools.Index.ReadPublishedGraph(ctx, index.PublishedGraphRequest{
		Member: member, VectorDigest: status.Scope.VectorDigest, Scanner: scanner,
		MaxManifestBytes: 1 << 20, MaxFileBytes: 1 << 20, MaxSourceBytes: 16 << 20,
		MaxFactBytes: 1 << 20, MaxFacts: 10000,
		AuthorizeGeneration: func(ctx context.Context, gotWorktree, gotProfile, digest string, epoch int64) error {
			if gotWorktree != worktree || gotProfile != profile || digest != member.PolicyDigest || epoch != member.PolicyEpoch {
				return fmt.Errorf("unexpected Dart generation")
			}
			return pools.CheckObservationBinding(ctx)
		},
		AuthorizePath: func(ctx context.Context, gotWorktree, name, digest string, epoch int64) error {
			if gotWorktree != worktree || digest != member.PolicyDigest || epoch != member.PolicyEpoch {
				return fmt.Errorf("unexpected Dart source binding")
			}
			return policy.CheckPath(name)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range graph.Snapshot.Manifest().Files {
		if source, ok := graph.Snapshot.File(f.Path); ok &&
			(*f.ContentHash != fmt.Sprintf("%x", sha256.Sum256(source.Bytes())) || *f.ByteLength != int64(len(source.Bytes()))) {
			t.Fatalf("Dart fact captured source mismatch for %s", f.Path)
		}
	}
	return graph, member.GenerationID
}

func dartGraphGap(graph *index.PublishedGraph, code string) bool {
	for _, gap := range graph.Coverage.Gaps {
		if gap.Code == code {
			return true
		}
	}
	return false
}

func hasDartEdge(graph *index.PublishedGraph, source, target, kind, reason string, start int) bool {
	for _, relation := range graph.Relations {
		if relation.SitePath != source || relation.Kind != kind || relation.Reason != reason ||
			relation.Range.StartByte != int64(start) || relation.TargetSymbolID == nil {
			continue
		}
		for _, symbol := range graph.Symbols {
			if symbol.SymbolID == *relation.TargetSymbolID && symbol.Path != nil && *symbol.Path == target {
				return true
			}
		}
	}
	return false
}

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
	"strings"
	"testing"
	"time"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/compose"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/model"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/store/sqlite"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/store/sqlite/index"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/store/sqlite/records"
)

func TestWindowsLargeRevisionUpgradeRollback(t *testing.T) {
	copyPath, git := os.Getenv("MCE4D_XL04_CLI_COPY"), os.Getenv("MCE4D_XL04_GIT")
	old := os.Getenv("MCE4D_XL10_OLD_CLI")
	if copyPath == "" || git == "" || old == "" {
		t.Skip("requires the validated XL00 copy and explicit old/current Windows packages")
	}
	if !filepath.IsAbs(copyPath) || !filepath.IsAbs(git) || !filepath.IsAbs(old) ||
		filepath.Base(copyPath) != "repo" || !strings.HasPrefix(filepath.Base(filepath.Dir(copyPath)), "20261125-xl00-") {
		t.Fatal("missing isolated source copy or packaged binaries")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	parent := t.TempDir()
	repo := filepath.Join(parent, "updated-copy")
	fallback := filepath.Join(parent, "rollback-copy")
	copyGit := func(args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(ctx, git, append([]string{"--no-optional-locks", "--no-replace-objects", "--no-lazy-fetch",
			"-c", "core.hooksPath=NUL", "-c", "core.autocrlf=false", "-c", "core.longpaths=true",
			"-c", "user.name=Maps rollback fixture", "-c", "user.email=fixture@example.invalid"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_COUNT=0", "GIT_TERMINAL_PROMPT=0")
		data, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("fixture Git: %v %s", err, data)
		}
		return data
	}
	copyGit("clone", "--local", "--no-hardlinks", "--no-checkout", "--", copyPath, repo)
	copyGit("clone", "--local", "--no-hardlinks", "--no-checkout", "--", copyPath, fallback)
	if tip := strings.TrimSpace(string(copyGit("-C", repo, "rev-parse", "HEAD"))); tip != scaleRevisionBase {
		t.Fatal("rollback fixture copy had unexpected commit")
	}
	const marker = "maps_rollback_scope_marker"
	const added = "maps-xl10-rollback.dart"
	body := []byte("const " + marker + " = 'fixture';\n")
	if err := os.WriteFile(filepath.Join(repo, added), body, 0600); err != nil {
		t.Fatal(err)
	}
	copyGit("-C", repo, "read-tree", scaleRevisionBase)
	copyGit("-C", repo, "add", "--force", "--", added)
	copyGit("-C", repo, "commit", "--no-verify", "--no-gpg-sign", "-m", "Maps rollback fixture")
	edited := strings.TrimSpace(string(copyGit("-C", repo, "rev-parse", "HEAD")))
	gitBytes, err := os.ReadFile(git)
	if err != nil {
		t.Fatal(err)
	}
	testWindowsPackagedProfile(t, func(ctx context.Context, f windowsRevisionFixture) {
		t.Setenv("MCE4D_WINDOWS_ROLE_IPC", "1")
		current := filepath.Join(f.bin, "mce4d.exe")
		binding := f.copies[0]
		legacy := f.copies[1]
		for i, root := range []string{repo, fallback} {
			payload, err := json.Marshal(model.PolicyAdminRequest{
				WorktreeID: f.copies[i].worktree, ExpectedEpoch: 1, Policy: model.PolicyConfig{
					SchemaVersion: 1, AllowedRoots: []string{root}, DeniedGlobs: []string{}, TrustedRulePaths: []string{},
					DependencyRoots: []string{}, AllowedExecutables: []model.AllowedExecutable{
						{Path: git, SHA256: fmt.Sprintf("%x", sha256.Sum256(gitBytes))},
					}, MaxFileBytes: 1 << 20, MaxSourceBytes: 1 << 20, MaxOutputBytes: 32768, SecretRulesVersion: "builtin-v1",
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := sqlite.SetWindowsCatalogPolicy(ctx, f.root, f.copies[i].worktree, payload); err != nil {
				t.Fatal(err)
			}
		}
		scope := []string{"--worktree-id", binding.worktree, "--profile-id", binding.profile}
		legacyScope := []string{"--worktree-id", legacy.worktree, "--profile-id", legacy.profile}
		command := func(executable, input string, args ...string) ([]byte, int) {
			t.Helper()
			cmd := exec.CommandContext(ctx, executable, args...)
			cmd.Env = append(os.Environ(), "MCE4D_HOME="+f.root, "MCE4D_WINDOWS_ROLE_IPC=1")
			cmd.Stdin = strings.NewReader(input)
			data, err := cmd.CombinedOutput()
			if err == nil {
				return data, 0
			}
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				t.Fatal(err)
			}
			return data, exit.ExitCode()
		}
		publish := func(executable, oid string, selected []string) {
			t.Helper()
			if data, code := command(executable, "", append(append([]string{"index"}, selected...), "--revision", oid)...); code != 0 ||
				!bytes.Contains(data, []byte("phase=published")) {
				t.Fatalf("index %s exit %d: %s", oid, code, data)
			}
		}
		status := func(executable string) ([]byte, int) {
			return command(executable, "{}", append(append([]string{}, scope...), "query", "status", "--input-json", "-")...)
		}
		publish(old, scaleRevisionBase, scope)
		publish(old, scaleRevisionBase, legacyScope)
		if data, code := status(current); code != 6 || !bytes.Contains(data, []byte(scaleRevisionBase)) {
			t.Fatalf("new reader refused old publication: exit %d %s", code, data)
		}
		legacyBackup := filepath.Join(f.root, "control", "worktrees", binding.worktree, "backups", "xl10-legacy")
		if out, code := command(current, "", "store", "backup", "--target", "worktree", "--worktree-id", binding.worktree,
			"--output", legacyBackup); code != 0 || !bytes.Contains(out, []byte(`"file_count":3`)) {
			t.Fatalf("legacy backup incomplete: exit %d %s", code, out)
		}
		manifest := filepath.Join(legacyBackup, "backup.json")
		restore := func(wait string) ([]byte, int) {
			return command(current, "", "store", "restore", "--manifest", manifest, "--confirm", "--wait-ms", wait)
		}
		var checked bool
		pause := errors.New("stop at existing working lease for rollback exercise")
		err = compose.RunWindowsRevisionIndex(ctx, f.root, "", binding.worktree, binding.profile, edited, 4, func(progress compose.NativeRevisionProgress) error {
			if progress.Phase != "staging" {
				return nil
			}
			if data, code := status(old); code != 6 || !bytes.Contains(data, []byte(scaleRevisionBase)) {
				return fmt.Errorf("old reader lost prior generation during upgrade: %d %s", code, data)
			}
			if data, code := restore("100"); code != 4 || !bytes.Contains(data, []byte("STORE_MAINTENANCE")) {
				return fmt.Errorf("rollback did not defer to the live writer: exit %d %s", code, data)
			}
			checked = true
			return pause
		})
		if !checked || !errors.Is(err, pause) {
			t.Fatalf("rollback while building not verified: %v", err)
		}
		if out, code := restore("5000"); code != 0 || !bytes.Contains(out, []byte(`"outcome":"restored"`)) {
			t.Fatalf("backup restore after pause failed: exit %d %s", code, out)
		}
		publish(old, scaleRevisionBase, scope)
		publish(current, edited, scope)
		if data, code := status(old); code == 0 || bytes.Contains(data, []byte(edited)) ||
			!bytes.Contains(data, []byte("STORE_RECOVERY_REQUIRED")) {
			t.Fatalf("old reader accepted unsupported child publication: exit %d %s", code, data)
		}
		for _, operation := range []string{"index", "watch"} {
			out, code := command(current, "", append([]string{operation}, scope...)...)
			if code != 3 || !bytes.Contains(out, []byte("REVISION_INDEX_ACTIVE")) {
				t.Fatalf("same-profile %s could mutate a pinned scope: exit %d %s", operation, code, out)
			}
		}
		if out, code := restore("5000"); code != 0 || !bytes.Contains(out, []byte(`"outcome":"restored"`)) {
			t.Fatalf("backup restore after publication failed: exit %d %s", code, out)
		}
		if out, code := command(current, "", "store", "recover", "--target", "worktree", "--worktree-id",
			binding.worktree, "--report-only"); code != 0 || !bytes.Contains(out, []byte(`"phase":"VERIFIED"`)) {
			t.Fatalf("recovery journal did not report completed restore: exit %d %s", code, out)
		}
		if out, code := status(old); code == 0 || !bytes.Contains(out, []byte("STORE_RECOVERY_REQUIRED")) {
			t.Fatalf("legacy reader accepted an unreadable head after index restore: exit %d %s", code, out)
		}
		if out, code := command(old, "{}", append(legacyScope, "query", "status", "--input-json", "-")...); code != 6 ||
			!bytes.Contains(out, []byte(scaleRevisionBase)) {
			t.Fatalf("isolated rollback scope did not preserve prior revision: exit %d %s", code, out)
		}
		recordState := func() records.State {
			t.Helper()
			pools, err := sqlite.OpenWindowsScopedPools(ctx, f.root, binding.worktree, binding.profile)
			if err != nil {
				t.Fatal(err)
			}
			state, err := pools.Records.ReadState(ctx, 100, func(ctx context.Context, id records.Identity) error {
				if id.WorktreeID != binding.worktree {
					return errors.New("unexpected records binding")
				}
				return pools.CheckObservationBinding(ctx)
			})
			if err := errors.Join(err, pools.Close()); err != nil {
				t.Fatal(err)
			}
			return state
		}
		restoredRecords := recordState()
		publish(current, edited, scope)
		if recordState() != restoredRecords {
			t.Fatal("rebuilding the derived store changed records state")
		}
		hash := fmt.Sprintf("%x", sha256.Sum256(body))
		_, err = sqlite.ReadWindowsPublishedRevision(ctx, f.root, binding.worktree, binding.profile,
			func(p sqlite.WindowsRevisionPublication, stage *index.RevisionStage) error {
				got, err := stage.ReadSourceRange(ctx, index.RevisionSourceRangeRequest{Path: added, FileSHA256: hash, End: int64(len(body))})
				if err != nil || p.Revision != edited || !bytes.Equal(got.Data, body) {
					return errors.New("rebuild after rollback did not reproduce the edited commit")
				}
				return nil
			})
		if err != nil || !bytes.Equal(copyGit("-C", repo, "show", edited+":"+added), body) {
			t.Fatalf("source or rebuilt index changed during rollback: %v", err)
		}
		t.Logf("old baseline %s read by new package; restore deferred during live writer, verified after pause and publish; backward-compatible scope retained old generation; rebuilt %s exact sha256=%s",
			scaleRevisionBase, edited, hash)
	}, repo, fallback)
}

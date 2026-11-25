package integration

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/compose"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/model"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/store/sqlite"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/store/sqlite/index"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/tools/bench/revisionscale"
	"golang.org/x/sys/windows"
)

const scaleRevisionBase = "1814ac67548595121026d86cb02d2d61cdb005af"
const scaleFixtureSeed = 250611

func TestWindowsLargeRevisionScale(t *testing.T) {
	sizeValue := os.Getenv("MCE4D_XL06_DECIMAL_BYTES")
	if sizeValue == "" {
		t.Skip("requires an explicit byte workload and the isolated Vittrade copy")
	}
	size, err := strconv.ParseInt(sizeValue, 10, 64)
	if err != nil || size < 1<<20 || size > 100_000_000_000 {
		t.Fatal("invalid scale workload size")
	}
	inputCopy, git := os.Getenv("MCE4D_XL04_CLI_COPY"), os.Getenv("MCE4D_XL04_GIT")
	trial := filepath.Dir(inputCopy)
	if !filepath.IsAbs(inputCopy) || filepath.Base(inputCopy) != "repo" || !strings.HasPrefix(filepath.Base(trial), "20261125-xl00-") ||
		!filepath.IsAbs(git) || !strings.EqualFold(filepath.VolumeName(inputCopy), filepath.VolumeName(os.TempDir())) ||
		!strings.EqualFold(filepath.VolumeName(inputCopy), filepath.VolumeName(os.Getenv("MCE4D_WIN_PACKAGE_FIXTURE"))) {
		t.Fatal("requires an isolated XL00 source copy with local fixtures on one measured volume")
	}
	reserve := uint64(20 << 30)
	budgetValue := os.Getenv("MCE4D_XL06_VOLUME_BUDGET")
	budget, err := strconv.ParseUint(budgetValue, 10, 64)
	if err != nil || budget < uint64(size)*5 {
		t.Fatal("choose a volume budget from the preceding measurement")
	}
	free, err := revisionDiskFree(inputCopy)
	if err != nil || free < budget || free-budget < reserve {
		t.Fatalf("preflight: free=%d planned_additional=%d reserve=%d err=%v", free, budget, reserve, err)
	}
	t.Logf("preflight volume=%s free_bytes=%d planned_additional_bytes=%d reserve_bytes=%d working_set_interval=%s", filepath.VolumeName(inputCopy), free, budget, reserve, revisionSampleInterval)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()
	guardCtx, stopGuard := context.WithCancel(ctx)
	defer stopGuard()
	guardStop := make(chan struct{})
	go func() {
		defer close(guardStop)
		timer := time.NewTicker(time.Second)
		defer timer.Stop()
		for {
			select {
			case <-guardCtx.Done():
				return
			case <-timer.C:
				available, err := revisionDiskFree(inputCopy)
				if err != nil || available <= reserve || available < free-budget {
					t.Logf("volume guard stopped fixture: initial=%d current=%d reserve=%d budget=%d err=%v", free, available, reserve, budget, err)
					cancel()
					return
				}
			}
		}
	}()
	defer func() { stopGuard(); <-guardStop }()

	repo := filepath.Join(t.TempDir(), "scale-repo")
	runGit := func(args ...string) []byte {
		t.Helper()
		prefix := []string{"--no-optional-locks", "--no-replace-objects", "--no-lazy-fetch", "-c", "core.longpaths=true",
			"-c", "core.hooksPath=NUL", "-c", "core.autocrlf=false", "-c", "gc.auto=0",
			"-c", "user.name=Maps scale fixture", "-c", "user.email=fixture@example.invalid"}
		cmd := exec.CommandContext(ctx, git, append(prefix, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_COUNT=0",
			"GIT_TERMINAL_PROMPT=0", "GIT_AUTHOR_DATE=2026-11-25T00:00:00Z", "GIT_COMMITTER_DATE=2026-11-25T00:00:00Z")
		var diagnostics bytes.Buffer
		cmd.Stderr = &diagnostics
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("fixture Git %s: %v %s", args[0], err, diagnostics.Bytes())
		}
		return out
	}
	runGit("clone", "--local", "--no-hardlinks", "--no-checkout", "--", inputCopy, repo)
	gitIn := func(args ...string) []byte { return runGit(append([]string{"-C", repo}, args...)...) }
	if tip := strings.TrimSpace(string(gitIn("rev-parse", "HEAD"))); tip != scaleRevisionBase {
		t.Fatal("fixture input revision mismatch")
	}
	gitIn("read-tree", scaleRevisionBase)
	start := time.Now()
	files, err := revisionscale.Write(ctx, repo, size, 0, scaleFixtureSeed)
	if err != nil {
		t.Fatal(err)
	}
	gitIn("add", "--force", "--", revisionscale.Directory)
	gitIn("commit", "--no-verify", "--no-gpg-sign", "-m", "Pinned Maps scale workload")
	revision := strings.TrimSpace(string(gitIn("rev-parse", "HEAD")))
	gitIn("repack", "-a", "-d", "--window=0", "--threads=2")
	gitIn("prune-packed")
	assertRevisionScaleGitTree(t, files, gitIn("ls-tree", "--full-tree", "-r", "-l", "-z", revision, "--", revisionscale.Directory))
	objects, _, err := revisionStateBytes(filepath.Join(repo, ".git", "objects"))
	if err != nil {
		t.Fatal(err)
	}
	var totalLines int64
	fixtureDigest := sha256.New()
	encode := json.NewEncoder(fixtureDigest)
	for _, file := range files {
		totalLines += file.Lines
		if err := encode.Encode(file); err != nil {
			t.Fatal(err)
		}
	}
	if size >= 1_000_000_000 && totalLines <= 1_000_000 {
		t.Fatalf("fixture lines below expected threshold: %d", totalLines)
	}
	t.Logf("fixture revision=%s base=%s seed=%d generated_paths=%d physical_lines=%d unique_generated_source_bytes=%d packed_repo_objects_bytes=%d oracle_sha256=%x preparation=%s",
		revision, scaleRevisionBase, scaleFixtureSeed, len(files), totalLines, size, objects, fixtureDigest.Sum(nil), time.Since(start))
	gitBytes, err := os.ReadFile(git)
	if err != nil {
		t.Fatal(err)
	}
	testWindowsPackagedProfile(t, func(_ context.Context, f windowsRevisionFixture) {
		binding := f.copies[0]
		writeScaleRuntimeConfig(t, f.root, max(16<<30, size*8))
		defaults := model.DefaultRuntimeConfig().Core
		raw, err := json.Marshal(model.PolicyAdminRequest{WorktreeID: binding.worktree, ExpectedEpoch: 1, Policy: model.PolicyConfig{
			SchemaVersion: 1, AllowedRoots: []string{repo}, DeniedGlobs: []string{}, TrustedRulePaths: []string{}, DependencyRoots: []string{},
			AllowedExecutables: []model.AllowedExecutable{{Path: git, SHA256: fmt.Sprintf("%x", sha256.Sum256(gitBytes))}},
			MaxFileBytes:       defaults.MaxFileBytes, MaxSourceBytes: defaults.MaxSourceBytesPerSnapshot,
			MaxOutputBytes: defaults.MaxOutputBytes, SecretRulesVersion: "builtin-v1",
		}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := sqlite.SetWindowsCatalogPolicy(ctx, f.root, binding.worktree, raw); err != nil {
			t.Fatal(err)
		}
		command := func(args ...string) *exec.Cmd {
			cmd := exec.CommandContext(ctx, filepath.Join(f.bin, "mce4d.exe"), args...)
			cmd.Env = append(os.Environ(), "MCE4D_HOME="+f.root, "MCE4D_WINDOWS_ROLE_IPC=1")
			return cmd
		}
		build := func(oid, label string) []byte {
			t.Helper()
			cmd := command("index", "--worktree-id", binding.worktree, "--profile-id", binding.profile, "--revision", oid)
			timing := scalePhaseTimes{start: time.Now(), times: make(map[string]time.Duration), report: func(elapsed time.Duration, phase string) {
				t.Logf("%s phase=%s after=%s", label, phase, elapsed)
			}}
			out, stats, err := measureRevisionCommand(ctx, f.root, reserve, cmd, &timing)
			t.Logf("%s revision=%s resources=%+v", label, oid, stats)
			t.Logf("%s phase_start_after_launch=%v", label, timing.times)
			if err != nil {
				lines := bytes.Split(bytes.TrimSpace(out), []byte{'\n'})
				t.Fatalf("%s failed: %v, final progress: %s", label, err, lines[len(lines)-1])
			}
			lines := bytes.Split(bytes.TrimSpace(out), []byte{'\n'})
			if len(lines) > 1 {
				t.Logf("%s first=%s", label, lines[0])
				t.Logf("%s before publication=%s", label, lines[len(lines)-2])
			}
			t.Logf("%s final=%s", label, lines[len(lines)-1])
			return out
		}
		build(revision, "cold_store")
		generation := checkRevisionScaleOracle(t, ctx, f, binding, filepath.Join(trial, "source-oracle.ndjson"), revision, files, size)
		if os.Getenv("MCE4D_XL06_CAPTURE_ONLY") == "1" {
			t.Log("capture-only measurement; workload updates and queries were not exercised")
			return
		}
		noOp := build(revision, "noop")
		if !bytes.Contains(noOp, []byte("generation="+generation)) || !bytes.Contains(noOp, []byte("git_shadow_bytes=0 git_tree_bytes=0 blob_reads=0 blob_bytes=0")) {
			t.Fatal("no-op changed generation or read Git")
		}
		changed := files[0]
		local := filepath.Join(repo, filepath.FromSlash(changed.Path))
		body, err := os.ReadFile(local)
		if err != nil {
			t.Fatal(err)
		}
		copy(body[changed.MarkerStart:], "maps_edited")
		if err := os.WriteFile(local, body, 0600); err != nil {
			t.Fatal(err)
		}
		changed.Marker = "maps_edited" + changed.Marker[len("maps_edited"):]
		changed.SHA256 = fmt.Sprintf("%x", sha256.Sum256(body))
		gitIn("add", "--force", "--", changed.Path)
		gitIn("commit", "--no-verify", "--no-gpg-sign", "-m", "One Maps scale fixture edit")
		edited := strings.TrimSpace(string(gitIn("rev-parse", "HEAD")))
		wantPause := errors.New("benchmark stops after a committed batch")
		var stagedJob string
		err = compose.RunWindowsRevisionIndex(ctx, f.root, "", binding.worktree, binding.profile, edited, 4,
			func(progress compose.NativeRevisionProgress) error {
				if progress.Phase != "staging" {
					return nil
				}
				stagedJob = progress.JobID
				status := command("--worktree-id", binding.worktree, "--profile-id", binding.profile, "query", "status", "--input-json", "-")
				status.Stdin = strings.NewReader("{}")
				out, err := status.CombinedOutput()
				if !bytes.Contains(out, []byte(generation)) {
					return fmt.Errorf("concurrent read did not see previous generation: %v", err)
				}
				t.Logf("pause after %d enumerated paths kept %s readable", progress.EnumeratedFiles, generation)
				return wantPause
			})
		if !errors.Is(err, wantPause) || !model.ValidDigest(stagedJob) {
			t.Fatalf("the staged job could not be paused safely: %v", err)
		}
		delta := build(edited, "resume_one_file")
		if !bytes.Contains(delta, []byte("job="+stagedJob)) {
			t.Fatal("the product did not resume the same job")
		}
		editedFiles := slices.Clone(files)
		editedFiles[0] = changed
		editedGeneration := checkRevisionScaleOracle(t, ctx, f, binding, filepath.Join(trial, "source-oracle.ndjson"), edited, editedFiles, size)
		if editedGeneration == generation {
			t.Fatal("the updated revision reused the published generation")
		}
		t.Log("query probes on the edited revision")
		measureScaleQueries(t, command, binding, editedGeneration, editedFiles, 3)
		if back := build(revision, "switch_pinned_branch_back"); !bytes.Contains(back, []byte("generation="+generation)) {
			t.Fatal("switch to original parent did not recover its authenticated publication")
		}
		tries := 30
		if size < 1_000_000_000 {
			tries = 3
		}
		t.Log("query series on the original revision")
		measureScaleQueries(t, command, binding, generation, files, tries)
	}, repo)
}

type scalePhaseTimes struct {
	start  time.Time
	times  map[string]time.Duration
	tail   []byte
	report func(time.Duration, string)
}

func (s *scalePhaseTimes) Write(data []byte) (int, error) {
	s.tail = append(s.tail, data...)
	for start := 0; ; {
		line, rest, ok := bytes.Cut(s.tail[start:], []byte{'\n'})
		if !ok {
			s.tail = s.tail[:copy(s.tail, s.tail[start:])]
			return len(data), nil
		}
		_, phase, ok := strings.Cut(string(line), " phase=")
		if ok {
			name, _, _ := strings.Cut(phase, " ")
			if _, seen := s.times[name]; !seen {
				elapsed := time.Since(s.start)
				s.times[name] = elapsed
				s.report(elapsed, name)
			}
		}
		start = len(s.tail) - len(rest)
	}
}

func assertRevisionScaleGitTree(t *testing.T, files []revisionscale.File, tree []byte) {
	t.Helper()
	records := bytes.Split(bytes.TrimSuffix(tree, []byte{0}), []byte{0})
	if len(records) != len(files) {
		t.Fatalf("Git tree has %d generated records, expected %d", len(records), len(files))
	}
	for i, raw := range records {
		identity, path, valid := strings.Cut(string(raw), "\t")
		meta := strings.Fields(identity)
		file := files[i]
		if !valid || path != file.Path || len(meta) != 4 || meta[1] != "blob" || meta[2] != file.ObjectID || meta[3] != strconv.FormatInt(file.Bytes, 10) {
			t.Fatalf("Git tree oracle mismatch for generated record %d", i)
		}
	}
}

func writeScaleRuntimeConfig(t *testing.T, root string, cache int64) {
	t.Helper()
	account, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	owner := account.User.Sid.String()
	sd, err := windows.SecurityDescriptorFromString("O:" + owner + "D:P(A;;FA;;;SY)(A;;FA;;;" + owner + ")")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "runtime.json")
	path, err := windows.UTF16PtrFromString(file)
	if err != nil {
		t.Fatal(err)
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	handle, err := windows.CreateFile(path, windows.GENERIC_WRITE, 0, &sa, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	f := os.NewFile(uintptr(handle), file)
	_, err = fmt.Fprintf(f, `{"schema_version":1,"core":{"index_timeout_ms":5400000,"max_worktree_cache_bytes":%d}}`, cache)
	if err := errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
}

func checkRevisionScaleOracle(t *testing.T, ctx context.Context, f windowsRevisionFixture, scope windowsRevisionTestBinding,
	baseOracle, revision string, files []revisionscale.File, syntheticBytes int64) string {
	t.Helper()
	input, err := os.Open(baseOracle)
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	expected := make(map[string]revisionscale.File, len(files)+4182)
	for _, row := range files {
		expected[row.Path] = row
	}
	scanner := bufio.NewScanner(input)
	for scanner.Scan() {
		var row revisionscale.File
		if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		expected[row.Path] = row
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if len(expected) != len(files)+4182 {
		t.Fatal("oracle input contains duplicate paths")
	}
	var generation string
	start := time.Now()
	volume, err := sqlite.ReadWindowsPublishedRevision(ctx, f.root, scope.worktree, scope.profile,
		func(p sqlite.WindowsRevisionPublication, stage *index.RevisionStage) error {
			if p.Revision != revision || p.Manifest.SourceBytes != syntheticBytes+36_497_998 ||
				p.Manifest.Entries != int64(len(expected)) || p.Manifest.SourceFiles != int64(len(files)+4093) {
				return fmt.Errorf("unexpected publication manifest: %+v", p)
			}
			generation = p.Generation
			counts := map[string]int{}
			err := stage.VisitRevisionInventory(ctx, func(row index.RevisionInventoryFile) error {
				want, exists := expected[row.Path]
				if !exists || row.Bytes != want.Bytes || row.Exclusion == "" && row.SHA256 != want.SHA256 ||
					want.Marker != "" && row.Exclusion != "" || row.Exclusion != "" && row.SHA256 != "" {
					return fmt.Errorf("published inventory differs at ordinal %d", row.Entry)
				}
				counts[row.Exclusion]++
				delete(expected, row.Path)
				return nil
			})
			if err != nil || len(expected) != 0 || counts["binary"] != 83 || counts["content_policy"] != 6 {
				return fmt.Errorf("oracle mismatch remaining=%d counts=%v: %w", len(expected), counts, err)
			}
			t.Logf("oracle revision=%s generation=%s manifest=%+v exclusions=%v", p.Revision, generation, p.Manifest, counts)
			return nil
		})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("oracle verified every path and admitted SHA256 in %s verified_io=%+v", time.Since(start), volume)
	return generation
}

func measureScaleQueries(t *testing.T, command func(...string) *exec.Cmd, binding windowsRevisionTestBinding, generation string, files []revisionscale.File, tries int) {
	t.Helper()
	run := func(target revisionscale.File, query string) (time.Duration, int, error) {
		start := time.Now()
		req := map[string]any{"query": query, "mode": "text", "limit": 1}
		for page := 1; page <= 1024; page++ {
			raw, _ := json.Marshal(req)
			cmd := command("--worktree-id", binding.worktree, "--profile-id", binding.profile, "query", "locate", "--input-json", "-")
			cmd.Stdin = bytes.NewReader(raw)
			out, err := cmd.Output()
			var exit *exec.ExitError
			if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 6) {
				return time.Since(start), page, err
			}
			parsed, err := model.DecodeResponseJSON(out, 131072, 4, "locate", false)
			if err != nil {
				return time.Since(start), page, err
			}
			data, ok := parsed.Data.(model.LocateData)
			if !ok {
				return time.Since(start), page, fmt.Errorf("missing locate result: %v", parsed.Status)
			}
			for _, candidate := range data.Candidates {
				for _, ref := range candidate.SourceRefs {
					if ref.Path != target.Path || ref.ContentHash != target.SHA256 || ref.GenerationID != generation ||
						ref.Range.StartByte != target.MarkerStart || ref.Range.EndByte != target.MarkerStart+int64(len(query)) {
						return time.Since(start), page, errors.New("locate hit failed exact marker oracle")
					}
					return time.Since(start), page, nil
				}
			}
			if parsed.Pagination.NextCursor == nil {
				if target.Path == "" && parsed.Pagination.EnumerationComplete {
					return time.Since(start), page, nil
				}
				return time.Since(start), page, errors.New("locate did not find the fixture marker")
			}
			req["cursor"] = *parsed.Pagination.NextCursor
		}
		return time.Since(start), 1024, errors.New("locate reached the benchmark page budget")
	}
	first := files[len(files)/2]
	cold, pages, err := run(first, first.Marker)
	t.Logf("first_query warmed_OS_cache latency=%s pages=%d err=%v", cold, pages, err)
	if err != nil {
		t.Fatal(err)
	}
	warm := make([]time.Duration, 0, tries)
	unique := tries
	if tries >= 30 {
		unique -= 6
	}
	for i := 0; i < tries; i++ {
		var target revisionscale.File
		var needle, kind string
		switch {
		case i < unique:
			target = files[i*(len(files)-1)/(unique-1)]
			needle, kind = target.Marker, "unique"
		case i < unique+3:
			target = files[0]
			needle, kind = "maps_probe_", "shared_first"
		default:
			needle, kind = fmt.Sprintf("maps_absent_marker_xl06_%d", i), "absent"
		}
		elapsed, pages, err := run(target, needle)
		t.Logf("warm_query=%d kind=%s path=%s end_to_end_latency=%s pages=%d err=%v", i, kind, target.Path, elapsed, pages, err)
		if err == nil {
			warm = append(warm, elapsed)
		}
	}
	if len(warm) != tries {
		t.Fatalf("query pass count %d/%d", len(warm), tries)
	}
	slices.Sort(warm)
	t.Logf("warm_query_ok=%d/%d p50=%s p95=%s", len(warm), tries, warm[(tries*50+99)/100-1], warm[(tries*95+99)/100-1])
}

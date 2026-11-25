package sqlite

import (
	"context"
	"crypto/sha1" // SHA-1 is the Git object identifier used by this source format.
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/inventory"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/model"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/paths"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/runtime"
	"golang.org/x/sys/windows"
)

// WindowsRevisionGit borrows deliberately limited streams from Git processes
// reading the owner's private object-only repository.
type WindowsRevisionGit struct {
	Tree        io.Reader
	OpenObject  func(context.Context, string) (io.ReadCloser, error)
	FinishTree  func() error
	Proof       io.ReadWriteSeeker
	ShadowBytes int64
	Parents     []string
}

func (o windowsStoreMaintenance) withWindowsRevisionGit(ctx context.Context, policy model.PolicyConfig, common *paths.Root,
	revision string, budget int64, verify func(context.Context) error, use func(WindowsRevisionGit) error) (resultErr error) {
	if use == nil || !validWindowsRevisionOID(revision) {
		return ErrProfileInput
	}
	git, release, err := openWindowsRevisionGitTool(ctx, policy)
	if err != nil {
		return fmt.Errorf("open approved Git: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, release()) }()
	sid, err := windows.StringToSid(o.profile.EngineSID)
	if err != nil {
		return err
	}
	return o.withWindowsRevisionObjects(ctx, common, budget, sid, verify, func(root string, proof io.ReadWriteSeeker, copied int64) (resultErr error) {
		start := func(args ...string) (*windowsRevisionGitChild, error) {
			return startWindowsRevisionGitChild(ctx, git, root, sid, o.profile.ControllerSID, args)
		}
		parents, err := verifyWindowsRevisionCommit(start, revision)
		if err != nil {
			return err
		}
		tree, err := start("ls-tree", "--full-tree", "-rlz", revision)
		if err != nil {
			return err
		}
		defer func() { resultErr = errors.Join(resultErr, tree.close()) }()
		_ = tree.stdin.Close()
		objects, err := start("cat-file", "--batch")
		if err != nil {
			return err
		}
		defer func() { resultErr = errors.Join(resultErr, objects.close()) }()
		blobs := inventory.NewRevisionBlobBatch(objects.stdin, objects.stdout)
		err = use(WindowsRevisionGit{Tree: tree.stdout, OpenObject: blobs.Open, FinishTree: tree.finish, Proof: proof, ShadowBytes: copied, Parents: parents})
		if err != nil {
			return err
		}
		if err := objects.stdin.Close(); err != nil {
			return err
		}
		return objects.finish()
	})
}

func openWindowsRevisionGitTool(ctx context.Context, p model.PolicyConfig) (_ string, _ func() error, resultErr error) {
	base, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return "", nil, err
	}
	var tool model.AllowedExecutable
	for _, exe := range p.AllowedExecutables {
		if !strings.EqualFold(filepath.Base(exe.Path), "git.exe") {
			continue
		}
		if tool.Path != "" {
			return "", nil, ErrGitObjectAuthority
		}
		tool = exe
	}
	// The native binary loads adjacent DLLs. Require the administrative
	// Program Files installation of Git for Windows, with no PATH lookup.
	rel, err := filepath.Rel(base, tool.Path)
	if err != nil || filepath.Clean(tool.Path) != tool.Path ||
		!strings.EqualFold(rel, `Git\ucrt64\bin\git.exe`) && !strings.EqualFold(rel, `Git\mingw64\bin\git.exe`) {
		return "", nil, ErrGitObjectAuthority
	}
	root, err := paths.OpenRoot(filepath.Dir(tool.Path))
	if err != nil {
		return "", nil, errors.Join(ErrGitObjectAuthority, err)
	}
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(resultErr, root.Close())
		}
	}()
	file, err := root.OpenImmutableExecutable("git.exe")
	if err != nil {
		return "", nil, errors.Join(ErrGitObjectAuthority, err)
	}
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(resultErr, file.Close())
		}
	}()
	h := sha256.New()
	const maximum = 64 << 20
	n, err := io.Copy(h, io.LimitReader(file, maximum+1))
	if err != nil || n < 1 || n > maximum || fmt.Sprintf("%x", h.Sum(nil)) != tool.SHA256 {
		return "", nil, errors.Join(ErrGitObjectAuthority, err)
	}
	if err := errors.Join(ctx.Err(), root.Verify()); err != nil {
		return "", nil, err
	}
	return tool.Path, func() error { return errors.Join(file.Close(), root.Close()) }, nil
}

type windowsRevisionGitChild struct {
	stdin, stdout *os.File
	job           *runtime.WindowsProcessJob
	process       windows.Handle
	stop          func() bool
	stopped       chan struct{}
}

func startWindowsRevisionGitChild(ctx context.Context, git, root string, sid *windows.SID, controller string,
	args []string) (_ *windowsRevisionGitChild, resultErr error) {
	sys, err := windows.GetWindowsDirectory()
	if err != nil {
		return nil, err
	}
	profile, err := windows.KnownFolderPath(windows.FOLDERID_Profile, 0)
	if err != nil {
		return nil, err
	}
	appData, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil {
		return nil, err
	}
	job, err := runtime.NewWindowsProviderJob()
	if err != nil {
		return nil, err
	}
	p := &windowsRevisionGitChild{job: job}
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(resultErr, p.close())
		}
	}()
	childIn, parentIn, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	p.stdin = parentIn
	defer childIn.Close()
	parentOut, childOut, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	p.stdout = parentOut
	defer childOut.Close()
	quiet, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		return nil, err
	}
	defer quiet.Close()
	// The process job limits private committed memory. Bound Git's mapped
	// pack windows separately so large compressed history cannot dominate RSS.
	safe := []string{"--no-pager", "--no-optional-locks", "--no-replace-objects", "--no-lazy-fetch",
		"-c", "protocol.allow=never", "-c", "core.longpaths=true",
		"-c", "core.packedGitWindowSize=32m", "-c", "core.packedGitLimit=128m", "--git-dir=."}
	environment := []string{"SystemRoot=" + sys, "USERPROFILE=" + profile, "LOCALAPPDATA=" + appData, "PATH=" + filepath.Dir(git) + ";" + filepath.Join(sys, "System32"),
		"HOME=" + root, "XDG_CONFIG_HOME=" + root, "TMP=" + root, "TEMP=" + root, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_COUNT=0", "GIT_TERMINAL_PROMPT=0", "GIT_PROTOCOL_FROM_USER=0"}
	p.process, err = job.StartChild(ctx, runtime.WindowsJobChild{Executable: git, Directory: root,
		Arguments: append(safe, args...), Environment: environment, AppContainer: sid, Stdin: childIn, Stdout: childOut, Stderr: quiet},
		func(process windows.Handle) error { return matchWindowsRole(process, sid.String(), controller) })
	if err != nil {
		return nil, fmt.Errorf("start restricted Git: %w", err)
	}
	p.stopped = make(chan struct{})
	p.stop = context.AfterFunc(ctx, func() {
		_ = windows.TerminateProcess(p.process, 72)
		close(p.stopped)
	})
	return p, nil
}

func (p *windowsRevisionGitChild) finish() error {
	status, err := windows.WaitForSingleObject(p.process, windows.INFINITE)
	if err != nil || status != windows.WAIT_OBJECT_0 {
		return errors.Join(ErrGitObjectAuthority, err)
	}
	var code uint32
	if err := windows.GetExitCodeProcess(p.process, &code); err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("restricted Git exited with status %d: %w", code, ErrGitObjectAuthority)
	}
	return nil
}

func (p *windowsRevisionGitChild) close() error {
	if p.stop != nil && !p.stop() {
		<-p.stopped
	}
	var err error
	if p.stdin != nil {
		if closeErr := p.stdin.Close(); !errors.Is(closeErr, os.ErrClosed) {
			err = errors.Join(err, closeErr)
		}
	}
	if p.stdout != nil {
		err = errors.Join(err, p.stdout.Close())
	}
	if p.process != 0 {
		err = errors.Join(err, windows.CloseHandle(p.process))
	}
	return errors.Join(err, p.job.Close())
}

func verifyWindowsRevisionCommit(start func(...string) (*windowsRevisionGitChild, error), revision string) ([]string, error) {
	small := func(option string) (string, error) {
		child, err := start("cat-file", option, revision)
		if err != nil {
			return "", err
		}
		_ = child.stdin.Close()
		raw, readErr := io.ReadAll(io.LimitReader(child.stdout, 64))
		return string(raw), errors.Join(readErr, child.finish(), child.close())
	}
	kind, err := small("-t")
	if err != nil || kind != "commit\n" {
		return nil, errors.Join(inventory.ErrRevisionObjectMissing, err)
	}
	declared, err := small("-s")
	if err != nil {
		return nil, err
	}
	size, err := strconv.ParseInt(strings.TrimSuffix(declared, "\n"), 10, 64)
	if err != nil || size <= 0 || size == math.MaxInt64 {
		return nil, ErrGitObjectAuthority
	}
	input, err := start("cat-file", "commit", revision)
	if err != nil {
		return nil, err
	}
	_ = input.stdin.Close()
	hash := sha1.New()
	_, _ = fmt.Fprintf(hash, "commit %d\x00", size)
	prefix := make(gitCommitPrefix, 0, 64<<10)
	num, readErr := io.Copy(io.MultiWriter(hash, &prefix), io.LimitReader(input.stdout, size+1))
	if num != size || fmt.Sprintf("%x", hash.Sum(nil)) != revision {
		return nil, errors.Join(ErrGitObjectAuthority, readErr, input.close())
	}
	if err := errors.Join(readErr, input.finish(), input.close()); err != nil {
		return nil, err
	}
	header, _, complete := strings.Cut(string(prefix), "\n\n")
	if !complete {
		return nil, nil
	} // Keep big or unusual Git headers on the cold path.
	var parents []string
	for _, line := range strings.Split(header, "\n") {
		if oid, found := strings.CutPrefix(line, "parent "); found && validWindowsRevisionOID(oid) {
			parents = append(parents, oid)
		}
	}
	return parents, nil
}

type gitCommitPrefix []byte

func (p *gitCommitPrefix) Write(raw []byte) (int, error) {
	keep := min(cap(*p)-len(*p), len(raw))
	*p = append(*p, raw[:keep]...)
	return len(raw), nil
}

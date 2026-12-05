package sqlite

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"strings"
	"time"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/paths"
	"golang.org/x/sys/windows"
)

var ErrGitObjectAuthority = errors.New("revision object source cannot be confined")

// copyWindowsGitObjectShadow supplies Git with a private object-only view.
// Git never receives repository config, refs, alternates, hooks or worktree
// files. All copied objects were opened by pinned handles under the scope.
func copyWindowsGitObjectShadow(ctx context.Context, common *paths.Root, shadow windowsMaintenanceFiles, maxBytes int64) (_ int64, resultErr error) {
	source, err := common.OpenDirectory("objects")
	if err != nil {
		return 0, errors.Join(ErrGitObjectAuthority, err)
	}
	defer func() { resultErr = errors.Join(resultErr, source.Close()) }()
	if err := rejectWindowsGitAlternates(source); err != nil {
		return 0, err
	}
	objects, err := shadow.newStagedWorktreeDirectory(ctx, "objects")
	if err != nil {
		return 0, err
	}
	defer func() { resultErr = errors.Join(resultErr, objects.control.Close()) }()
	refs, err := shadow.newStagedWorktreeDirectory(ctx, "refs")
	if err != nil {
		return 0, err
	}
	if err := refs.control.Close(); err != nil {
		return 0, err
	}
	for name, body := range map[string]string{
		"HEAD":   "ref: refs/heads/unused\n",
		"config": "[core]\nrepositoryformatversion = 0\nbare = true\n",
	} {
		if err := writeWindowsScratchFile(ctx, shadow.control, shadow.acl, []string{name}, []byte(body)); err != nil {
			return 0, err
		}
	}
	remaining := maxBytes
	buffer := make([]byte, 1<<20)
	err = scanWindowsGitObjectDirectory(ctx, source, func(entry os.DirEntry) error {
		name := entry.Name()
		if name != "pack" && !gitHex(name, 2) {
			return nil
		}
		if !entry.IsDir() {
			return ErrGitObjectAuthority
		}
		from, err := source.OpenDirectory(name)
		if err != nil {
			return errors.Join(ErrGitObjectAuthority, err)
		}
		to, err := objects.newStagedWorktreeDirectory(ctx, name)
		if err != nil {
			return errors.Join(err, from.Close())
		}
		err = scanWindowsGitObjectDirectory(ctx, from, func(entry os.DirEntry) error {
			leaf := entry.Name()
			supported := gitHex(leaf, 38)
			if name == "pack" {
				stem, suffix, found := strings.Cut(leaf, ".")
				if found && suffix == "promisor" {
					return ErrGitObjectAuthority
				}
				supported = found && (suffix == "idx" || suffix == "pack") &&
					strings.HasPrefix(stem, "pack-") && gitHex(strings.TrimPrefix(stem, "pack-"), 40)
			}
			if !supported {
				return nil
			}
			return copyWindowsRevisionObject(ctx, from, to, leaf, buffer, &remaining)
		})
		return errors.Join(err, to.control.Close(), from.Close())
	})
	if err != nil {
		return 0, err
	}
	if err := errors.Join(rejectWindowsGitAlternates(source), common.Verify(), shadow.control.Verify()); err != nil {
		return 0, err
	}
	return maxBytes - remaining, nil
}

func gitHex(value string, length int) bool {
	if len(value) != length || value != strings.ToLower(value) {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func rejectWindowsGitAlternates(objects *paths.Root) error {
	for _, name := range []string{"info/alternates", "info/http-alternates"} {
		file, err := objects.OpenImmutableRegular(name)
		if err == nil {
			return errors.Join(ErrGitObjectAuthority, file.Close())
		}
		if !errors.Is(err, os.ErrNotExist) {
			return errors.Join(ErrGitObjectAuthority, err)
		}
	}
	return nil
}

func scanWindowsGitObjectDirectory(ctx context.Context, root *paths.Root, use func(os.DirEntry) error) (resultErr error) {
	dir, err := root.DirectoryHandle()
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, dir.Close()) }()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := dir.ReadDir(128)
		for _, entry := range entries {
			if err := use(entry); err != nil {
				return err
			}
		}
		if errors.Is(err, io.EOF) {
			return root.Verify()
		}
		if err != nil {
			return err
		}
	}
}

func copyWindowsRevisionObject(ctx context.Context, from *paths.Root, to windowsMaintenanceFiles, name string, buffer []byte, remaining *int64) (resultErr error) {
	source, err := from.OpenImmutableRegular(name)
	if err != nil {
		return errors.Join(ErrGitObjectAuthority, err)
	}
	defer func() { resultErr = errors.Join(resultErr, source.Close()) }()
	info, err := source.Stat()
	if err != nil {
		return err
	}
	if info.Size() < 1 || info.Size() > *remaining {
		return ErrStateLimit
	}
	dir, err := to.directory(ctx)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, dir.Close()) }()
	desc, err := to.acl.descriptor()
	if err != nil {
		return err
	}
	copy, err := paths.OpenWindowsEntry(dir, name, desc, false, windows.FILE_CREATE, 0)
	if err != nil {
		return windowsRevisionDiskError(err)
	}
	defer func() { resultErr = errors.Join(resultErr, copy.Close()) }()
	if err := errors.Join(to.acl.check(copy), paths.VerifyRegularFile(copy)); err != nil {
		return err
	}
	for offset := int64(0); offset < info.Size(); {
		block := buffer[:min(int64(len(buffer)), info.Size()-offset)]
		if err := readLogicalAt(ctx, source, block, offset); err != nil {
			return err
		}
		n, err := copy.Write(block)
		if err != nil {
			return windowsRevisionDiskError(err)
		}
		if n != len(block) {
			return io.ErrShortWrite
		}
		offset += int64(n)
	}
	*remaining -= info.Size()
	return errors.Join(from.Verify(), paths.VerifyRegularFile(source), to.control.Verify(), ctx.Err())
}

func (o windowsStoreMaintenance) withWindowsRevisionObjects(ctx context.Context, common *paths.Root, budget int64, reader *windows.SID,
	verify func(context.Context) error, use func(string, io.ReadWriteSeeker, int64) error) (resultErr error) {
	if budget <= 0 || use == nil {
		return ErrProfileInput
	}
	if err := verify(ctx); err != nil {
		return err
	}
	parent, err := openWindowsRenameDirectory(ctx, o.files, "scratch")
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, parent.control.Close()) }()
	leaf := "revision-git-" + o.job
	acl := windowsControlACL{owner: parent.acl.owner, reader: reader}
	shadow, err := windowsRevisionFolder(ctx, parent, leaf, acl, true)
	if err != nil {
		return err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		resultErr = errors.Join(resultErr, shadow.control.Close(), paths.RemoveWindowsOwnedTree(cleanup, parent.control, leaf))
	}()
	name, err := shadow.control.CanonicalPath()
	if err != nil {
		return err
	}
	vol, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	var available uint64
	if err := windows.GetDiskFreeSpaceEx(vol, &available, nil, nil); err != nil {
		return err
	}
	const reserve = 64 << 20
	if available <= reserve {
		return ErrStateLimit
	}
	remaining := int64(min(available-reserve, uint64(budget)))
	copied, err := copyWindowsGitObjectShadow(ctx, common, shadow, remaining)
	if err != nil {
		return err
	}
	dir, err := shadow.directory(ctx)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, dir.Close()) }()
	desc, err := (windowsControlACL{owner: shadow.acl.owner}).descriptor()
	if err != nil {
		return err
	}
	proof, err := paths.OpenWindowsEntry(dir, "chunks.sha256", desc, false, windows.FILE_CREATE, 0)
	if err != nil {
		return windowsRevisionDiskError(err)
	}
	defer func() { resultErr = errors.Join(resultErr, proof.Close()) }()
	if err := errors.Join(verify(ctx), shadow.acl.check(proof)); err != nil {
		return err
	}
	return errors.Join(use(name, proof, copied), verify(ctx))
}

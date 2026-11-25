// Package dartprovider launches a Windows installation's approved Dart worker.
package dartprovider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/analysis/providers"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/model"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/paths"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/ports"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/runtime"
)

const (
	ProviderID           = "mce4d-dart"
	Executable           = "worker.exe"
	MaxSourceBytes       = 16 << 20
	maxInstallationBytes = 256 << 20
)

// InstallationDigests reads the protected runtime and rejects entries outside
// the installed executable and SDK inputs. The SDK digest includes file names
// as well as content so removing or moving a library changes the profile.
func InstallationDigests(ctx context.Context, tool *paths.Root) (worker, sdk string, err error) {
	name, err := tool.CanonicalPath()
	if err != nil {
		return "", "", err
	}
	remaining := int64(maxInstallationBytes)
	aggregate := sha256.New()
	_, _ = io.WriteString(aggregate, "MCE4D-DART-SDK1\x00")
	version, libs := false, 0
	if err := fs.WalkDir(os.DirFS(name), ".", func(rel string, entry fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if e := ctx.Err(); e != nil {
			return e
		}
		if entry.IsDir() {
			if rel == "." || rel == "sdk" || rel == "sdk/lib" || strings.HasPrefix(rel, "sdk/lib/") {
				return nil
			}
			return providers.ErrAuthority
		}
		if !entry.Type().IsRegular() || rel != Executable && rel != "sdk/version" && !strings.HasPrefix(rel, "sdk/lib/") {
			return providers.ErrAuthority
		}
		file, e := tool.OpenRegular(rel)
		if e != nil {
			return e
		}
		hash := sha256.New()
		length, e := io.Copy(hash, io.LimitReader(file, remaining+1))
		if e := errors.Join(e, file.Close()); e != nil {
			return e
		}
		if length > remaining {
			return providers.ErrBudget
		}
		remaining -= length
		digest := hex.EncodeToString(hash.Sum(nil))
		switch rel {
		case Executable:
			worker = digest
		case "sdk/version":
			version = true
		default:
			libs++
		}
		if rel != Executable {
			_, _ = fmt.Fprintf(aggregate, "%s\x00%s\x00", rel, digest)
		}
		return nil
	}); err != nil {
		return "", "", err
	}
	if worker == "" || !version || libs == 0 {
		return "", "", providers.ErrAuthority
	}
	return worker, hex.EncodeToString(aggregate.Sum(nil)), tool.Verify()
}

func AnalyzeWindows(ctx context.Context, tool, capture *paths.Root, _ string, job ports.ProviderJob,
	sink ports.ProviderSink) (model.ProviderDone, error) {
	profile, ok := job.Start.Profile.(*model.DartProfile)
	if !ok || job.Start.ProviderID != ProviderID {
		return model.ProviderDone{}, providers.ErrAuthority
	}
	check := func() error {
		worker, sdk, err := InstallationDigests(ctx, tool)
		if err != nil || worker != profile.ProviderDigest || sdk != profile.SDKDigest {
			return errors.Join(providers.ErrAuthority, err)
		}
		return nil
	}
	if err := check(); err != nil {
		return model.ProviderDone{}, err
	}
	home, err := tool.CanonicalPath()
	if err != nil {
		return model.ProviderDone{}, err
	}
	done, err := providers.RunWindowsProvider(ctx, capture, job, runtime.WindowsJobChild{
		Executable: filepath.Join(home, Executable), Directory: home,
		Arguments: []string{filepath.Join(home, "sdk")},
	}, sink)
	if err != nil {
		return model.ProviderDone{}, err
	}
	return done, check()
}

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/app"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/model"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/runtime"
)

type RevisionGCOutcome struct {
	Eligible bool `json:"eligible"`
	Removed  bool `json:"removed"`
}

type RunRevisionGC func(context.Context, string, string, string, bool) (RevisionGCOutcome, error)

func runRevisionGC(ctx context.Context, args []string, config string, stdout, stderr io.Writer, run RunRevisionGC) int {
	diagnostic := func(message string, code int) int {
		_, _ = fmt.Fprintln(stderr, "mce4d: "+message)
		return code
	}
	report := len(args) == 8 || len(args) == 9 && args[8] == "--report-only"
	apply := len(args) == 10 && args[8] == "--apply" && args[9] == "--confirm"
	if !report && !apply || config != "" || args[2] != "--worktree-id" || args[4] != "--profile-id" || args[6] != "--revision-job" ||
		!model.ValidUUID(args[3]) || !model.ValidDigest(args[5]) || !model.ValidDigest(args[7]) {
		return diagnostic("revision GC requires a protected profile and explicit job digest. Apply requires --confirm.", 2)
	}
	if run == nil {
		return diagnostic("authorized revision GC unavailable", 3)
	}
	bounded, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	outcome, err := run(bounded, args[3], args[5], args[7], apply)
	switch {
	case errors.Is(err, runtime.ErrWorktreeBusy), errors.Is(err, runtime.ErrStoreMaintenance),
		errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return diagnostic("revision GC paused; inspect the selected job before retrying", 4)
	case errors.Is(err, app.ErrCoreStoreRecovery), errors.Is(err, ErrIndexRecovery):
		return diagnostic("STORE_RECOVERY_REQUIRED. Inspect the selected job before retrying.", 3)
	case errors.Is(err, ErrBindingDenied), errors.Is(err, app.ErrCoreAuthentication):
		return diagnostic("revision GC scope is not authorized", 3)
	case err != nil || outcome.Removed && !outcome.Eligible:
		return diagnostic("revision GC outcome requires inspection", 5)
	}
	return writeJSON(stdout, stderr, struct {
		WorktreeID string `json:"worktree_id"`
		ProfileID  string `json:"profile_id"`
		Job        string `json:"job"`
		ReportOnly bool   `json:"report_only"`
		RevisionGCOutcome
	}{args[3], args[5], args[7], report, outcome})
}

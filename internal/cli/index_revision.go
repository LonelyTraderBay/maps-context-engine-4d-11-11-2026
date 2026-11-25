package cli

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/app"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/model"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/runtime"
)

type RevisionIndexRequest struct {
	ConfigPath, WorktreeID, ProfileID, CommitOID string
}

type RevisionIndexProgress struct {
	JobID, Revision, Phase, GenerationID        string
	InventoryComplete                           bool
	EnumeratedFiles, IndexedFiles, IndexedBytes int64
	GitShadowBytes, GitTreeBytes                int64
	BlobReads, BlobBytes                        int64
	InventoryMs, SourceMs, StoreMs              int64
}

type RunRevisionIndex func(context.Context, RevisionIndexRequest, func(RevisionIndexProgress) error) error

var ErrRevisionDraftSuperseded = errors.New("revision draft expected an older active head")

func runRevisionIndex(ctx context.Context, args []string, config string, stderr io.Writer, run RunRevisionIndex) int {
	diagnostic := func(message string, code int) int {
		_, _ = fmt.Fprintln(stderr, "mce4d: "+message)
		return code
	}
	if len(args) != 7 || args[0] != "index" || args[1] != "--worktree-id" || args[3] != "--profile-id" || args[5] != "--revision" {
		return diagnostic("index --revision requires an explicit worktree, profile and full commit", 2)
	}
	oid := args[6]
	if len(oid) != 40 || oid != strings.ToLower(oid) || !model.ValidUUID(args[2]) || !model.ValidDigest(args[4]) {
		return diagnostic("invalid revision or index binding", 2)
	}
	if _, err := hex.DecodeString(oid); err != nil {
		return diagnostic("invalid revision or index binding", 2)
	}
	if run == nil {
		return diagnostic("authorized revision index owner unavailable", 3)
	}
	published := false
	progress := func(value RevisionIndexProgress) error {
		if published || !model.ValidDigest(value.JobID) || value.Revision != oid ||
			value.IndexedFiles < 0 || value.EnumeratedFiles < value.IndexedFiles || value.IndexedBytes < 0 ||
			value.GitShadowBytes < 0 || value.GitTreeBytes < 0 || value.BlobReads < 0 || value.BlobBytes < 0 ||
			value.InventoryMs < 0 || value.SourceMs < 0 || value.StoreMs < 0 {
			return errors.New("invalid revision index progress")
		}
		switch value.Phase {
		case "inventory", "staging", "sealing":
			if value.GenerationID != "" {
				return errors.New("unpublished revision reported a generation")
			}
		case "published":
			if !value.InventoryComplete || !model.ValidUUID(value.GenerationID) {
				return errors.New("incomplete revision publication")
			}
		default:
			return errors.New("invalid revision index phase")
		}
		remaining := "unknown"
		if value.InventoryComplete {
			remaining = "0"
		}
		extra := ""
		if value.Phase == "published" {
			extra = " generation=" + value.GenerationID + ", text indexed, semantic unavailable"
		}
		_, err := fmt.Fprintf(stderr, "mce4d: revision=%s job=%s phase=%s enumerated=%d indexed=%d bytes=%d inventory_remaining=%s git_shadow_bytes=%d git_tree_bytes=%d blob_reads=%d blob_bytes=%d inventory_ms=%d source_ms=%d store_ms=%d%s\n",
			value.Revision, value.JobID, value.Phase, value.EnumeratedFiles, value.IndexedFiles, value.IndexedBytes, remaining,
			value.GitShadowBytes, value.GitTreeBytes, value.BlobReads, value.BlobBytes,
			value.InventoryMs, value.SourceMs, value.StoreMs, extra)
		published = err == nil && value.Phase == "published"
		return err
	}
	err := run(ctx, RevisionIndexRequest{ConfigPath: config, WorktreeID: args[2], ProfileID: args[4], CommitOID: oid}, progress)
	switch {
	case err == nil && published:
		return 0
	case errors.Is(err, ErrIndexRecovery), errors.Is(err, app.ErrCoreStoreRecovery):
		return diagnostic("revision index outcome requires reconciliation before retrying", 3)
	case errors.Is(err, ErrRevisionDraftSuperseded):
		return diagnostic("REVISION_DRAFT_SUPERSEDED. Resume with the original expected head or prepare a separate profile.", 3)
	case errors.Is(err, app.ErrCoreUnsupported):
		return diagnostic("pinned source or approved Git capability unavailable", 3)
	case errors.Is(err, ErrBindingDenied), errors.Is(err, app.ErrCoreAuthentication):
		return diagnostic("revision index scope is not authorized", 3)
	case ctx.Err() != nil, errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded),
		errors.Is(err, runtime.ErrWorktreeBusy), errors.Is(err, runtime.ErrStoreMaintenance), errors.Is(err, app.ErrCoreLimit):
		return diagnostic("revision indexing paused at a deadline, lock or capacity limit", 4)
	default:
		return diagnostic("revision publication could not be confirmed", 5)
	}
}

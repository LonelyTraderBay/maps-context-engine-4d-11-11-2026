package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/app"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/runtime"
)

func TestIndexRevisionCommand(t *testing.T) {
	worktree := "11111111-1111-4111-8111-111111111111"
	profile := strings.Repeat("a", 64)
	oid := strings.Repeat("b", 40)
	args := []string{"index", "--worktree-id", worktree, "--profile-id", profile, "--revision", oid}
	run := func(args []string, deps Dependencies) (int, string, string) {
		t.Helper()
		var out, stderr bytes.Buffer
		deps.CPUs = 2
		code := Run(context.Background(), args, io.NopCloser(strings.NewReader("")), &out, &stderr, deps)
		return code, out.String(), stderr.String()
	}
	m := Dependencies{IndexRevision: func(_ context.Context, request RevisionIndexRequest, progress func(RevisionIndexProgress) error) error {
		if request != (RevisionIndexRequest{WorktreeID: worktree, ProfileID: profile, CommitOID: oid}) {
			t.Fatalf("wrong index request: %+v", request)
		}
		state := RevisionIndexProgress{JobID: profile, Revision: oid, Phase: "staging", EnumeratedFiles: 100001, IndexedFiles: 99999, IndexedBytes: 1500000}
		if err := progress(state); err != nil {
			return err
		}
		state.Phase, state.GenerationID, state.InventoryComplete = "published", worktree, true
		state.IndexedFiles = 100000
		return progress(state)
	}}
	for i := 0; i < 2; i++ {
		code, stdout, stderr := run(args, m)
		if code != 0 || stdout != "" || !strings.Contains(stderr, "enumerated=100001") ||
			!strings.Contains(stderr, "inventory_remaining=unknown") || !strings.Contains(stderr, "phase=published") ||
			!strings.Contains(stderr, "text indexed, semantic unavailable") {
			t.Fatalf("revision invocation %d: %d stdout=%q stderr=%q", i, code, stdout, stderr)
		}
	}
	for _, invalid := range [][]string{
		args[:6],
		append(append([]string{}, args[:6]...), "main"),
		append(append([]string{}, args[:6]...), oid[:8]),
		append(append([]string{}, args[:6]...), strings.ToUpper(oid)),
		append(append([]string{}, args...), "--revision", oid),
		append(append([]string{}, args...), "--full"),
		append([]string{"watch"}, args[1:]...),
	} {
		called := false
		deps := Dependencies{IndexRevision: func(context.Context, RevisionIndexRequest, func(RevisionIndexProgress) error) error {
			called = true
			return nil
		}}
		if code, stdout, _ := run(invalid, deps); code != 2 || stdout != "" || called {
			t.Fatalf("invalid invocation entered owner: %v code=%d called=%t", invalid, code, called)
		}
	}
	for _, tc := range []struct {
		err  error
		code int
	}{
		{nil, 5},
		{app.ErrCoreUnsupported, 3},
		{ErrBindingDenied, 3},
		{ErrIndexRecovery, 3},
		{runtime.ErrWorktreeBusy, 4},
		{app.ErrCoreLimit, 4},
		{context.Canceled, 4},
		{errors.New("sensitive_path_hint"), 5},
	} {
		code, stdout, stderr := run(args, Dependencies{IndexRevision: func(context.Context, RevisionIndexRequest, func(RevisionIndexProgress) error) error {
			return tc.err
		}})
		if code != tc.code || stdout != "" || strings.Contains(stderr, "sensitive_path_hint") {
			t.Fatalf("unsafe error reporting: got %d, expected %d, stdout=%q stderr=%q", code, tc.code, stdout, stderr)
		}
	}
	if code, _, _ := run(args, Dependencies{}); code != 3 {
		t.Fatalf("missing owner should report an unavailable capability: %d", code)
	}
}

package compose

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/app"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/model"
)

func TestWindowsRevisionLocateRejectsRelationFocus(t *testing.T) {
	var request model.LocateRequest
	if err := json.Unmarshal([]byte(`{"mode":"evidence","query":"pollWorkspace","relation_focus":"callers"}`), &request); err != nil {
		t.Fatal(err)
	}
	// A missing installation exposes accidental revision access.
	backend := &windowsRevisionReads{installation: t.TempDir()}
	_, err := backend.Locate(context.Background(), app.CorePrincipal{}, request, app.CoreCallOptions{})
	if !errors.Is(err, app.ErrCoreUnsupported) {
		t.Fatalf("Locate error = %v, want %v before reading the revision", err, app.ErrCoreUnsupported)
	}
}

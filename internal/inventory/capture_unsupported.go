//go:build !linux && !windows

package inventory

import (
	"context"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/paths"
)

func readObservedRegular(context.Context, *paths.Root, string, int, bool) ([]byte, error) {
	return nil, paths.ErrUnsupported
}

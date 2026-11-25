package compose

import (
	"context"
	"errors"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/app"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/contextpack"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/explorer"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/model"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/store/sqlite"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/store/sqlite/index"
)

func (b *windowsRevisionReads) Check(ctx context.Context) error {
	return b.pools.CheckObservationBinding(ctx)
}

func (b *windowsRevisionReads) Read(ctx context.Context, request model.Request, options app.CoreCallOptions) (out explorer.ReadResult, err error) {
	if err := b.AuthorizeRequest(ctx, b.principal, "", request); err != nil {
		return out, err
	}
	var pinned model.ScopeVector
	err = b.withRevision(ctx, func(published sqlite.WindowsRevisionPublication, stage *index.RevisionStage) error {
		pinned = published.Scope
		response := revisionReadResponse(options, published)
		switch value := request.(type) {
		case model.StatusRequest:
			if err := revisionReadScope(value.Scope, published); err != nil {
				return err
			}
			if value.Verify != nil && *value.Verify == "workspace" {
				response.Freshness.Status = "unknown"
			}
			response.Data = b.revisionStatusData(published, response.Coverage.Capabilities)
		case model.SourceReadRequest:
			source, err := readWindowsRevisionSource(ctx, published, stage, value, &response)
			if err != nil {
				return err
			}
			response.Data = source
			response.Pagination.ReturnedCount = 1
		case model.GraphQueryRequest:
			if err := revisionReadScope(value.Scope, published); err != nil {
				return err
			}
			if value.Cursor != nil {
				return contextpack.ErrCursorExpired
			}
			nodes, edges := []model.GraphNode{}, []model.GraphEdge{}
			digest, err := model.SubgraphDigest(published.Scope, nodes, edges, 32768)
			if err != nil {
				return err
			}
			response.Data = model.GraphData{Operation: "graph_query", Nodes: nodes, Edges: edges, SubgraphDigest: digest}
		default:
			return app.ErrCoreUnsupported
		}
		blocks, err := encodeResponse(response)
		if err != nil {
			return err
		}
		if len(blocks) != 1 {
			return app.ErrCoreBackend
		}
		out.Body = blocks[0]
		return nil
	})
	if err != nil {
		return explorer.ReadResult{}, err
	}
	out.Recheck = func(ctx context.Context) error {
		return b.withRevision(ctx, func(published sqlite.WindowsRevisionPublication, stage *index.RevisionStage) error {
			if err := model.ComparePinnedScope(pinned, published.Scope, 32768); err != nil {
				return err
			}
			if request, ok := request.(model.SourceReadRequest); ok {
				response := revisionReadResponse(options, published)
				_, err := readWindowsRevisionSource(ctx, published, stage, request, &response)
				return err
			}
			return nil
		})
	}
	return out, nil
}

func readWindowsRevisionSource(ctx context.Context, published sqlite.WindowsRevisionPublication, stage *index.RevisionStage,
	request model.SourceReadRequest, response *model.Response) (model.SourceData, error) {
	ref := request.SourceRef
	if _, err := model.MatchPinnedSource(published.Scope, ref, nil, 32768); err != nil {
		return model.SourceData{}, contextpack.ErrCursorExpired
	}
	if request.MaxOutputBytes != nil {
		response.Budget.MaxOutputBytes = min(response.Budget.MaxOutputBytes, *request.MaxOutputBytes)
	}
	if ref.Range.EndByte-ref.Range.StartByte > response.Budget.MaxOutputBytes {
		return model.SourceData{}, contextpack.ErrItemTooLarge
	}
	value, err := stage.ReadSourceRange(ctx, index.RevisionSourceRangeRequest{Path: ref.Path, FileSHA256: ref.ContentHash,
		Start: ref.Range.StartByte, End: ref.Range.EndByte})
	if err != nil {
		return model.SourceData{}, errors.Join(app.ErrValidationPrecondition, err)
	}
	return model.SourceData{Operation: "source_read", SourceRef: ref, Content: string(value.Data)}, nil
}

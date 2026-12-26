package mcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const tracerName = "node-performance/inbound/mcp"

// traceToolCalls starts one span per tools/call, including the calls the SDK
// itself refuses (unknown tool, invalid arguments). The tool name is
// client-chosen, so only the registered names reach the span; no error text is
// recorded.
func traceToolCalls(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		params, ok := req.GetParams().(*mcp.CallToolParamsRaw)
		if method != "tools/call" || !ok {
			return next(ctx, method, req)
		}
		name := "unknown"
		switch params.Name {
		case toolGetScorecard, toolListScorecardsByGrade:
			name = params.Name
		}
		ctx, span := otel.Tracer(tracerName).Start(ctx, "mcp.tool "+name,
			trace.WithAttributes(attribute.String("mcp.tool.name", name)))
		defer span.End()

		result, err := next(ctx, method, req)
		if res, isTool := result.(*mcp.CallToolResult); err != nil || (isTool && res != nil && res.IsError) {
			span.SetStatus(codes.Error, "tool call failed")
		}
		return result, err
	}
}

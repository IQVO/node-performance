package mcp_test

import (
	"context"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestEachToolCallIsOneSpanWithABoundedName(t *testing.T) {
	prev := otel.GetTracerProvider()
	t.Cleanup(func() { otel.SetTracerProvider(prev) })
	recorder := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))
	h := newHarness(t, nodeFixture())

	h.call(t, "get_scorecard", map[string]any{"nodeId": "N-0042"})
	h.call(t, "get_scorecard", map[string]any{"nodeId": "N-9999"})
	_, _ = h.session.CallTool(context.Background(), &sdk.CallToolParams{Name: "client-chosen-secret"})

	want := []struct {
		name string
		code codes.Code
	}{
		{"mcp.tool get_scorecard", codes.Unset},
		{"mcp.tool get_scorecard", codes.Error},
		{"mcp.tool unknown", codes.Error},
	}
	spans := recorder.Ended()
	if len(spans) != len(want) {
		t.Fatalf("spans = %d, want %d", len(spans), len(want))
	}
	for i, w := range want {
		if spans[i].Name() != w.name || spans[i].Status().Code != w.code {
			t.Errorf("span %d = %q %v, want %q %v", i, spans[i].Name(), spans[i].Status().Code, w.name, w.code)
		}
	}
}

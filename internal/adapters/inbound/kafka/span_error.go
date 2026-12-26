package kafka

import (
	"context"
	"errors"

	"go.opentelemetry.io/otel/trace"
)

// spanError carries the consume span a handling error happened in, so the run
// loop's log lines and the dead-letter publish join that trace.
type spanError struct {
	error
	sc trace.SpanContext
}

// Unwrap keeps errors.Is/As working through the wrapper.
func (e spanError) Unwrap() error { return e.error }

// withSpanOf returns ctx carrying err's consume span, if it has one.
func withSpanOf(ctx context.Context, err error) context.Context {
	var se spanError
	if errors.As(err, &se) && se.sc.IsValid() {
		return trace.ContextWithSpanContext(ctx, se.sc)
	}
	return ctx
}

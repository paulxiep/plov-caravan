package wire

import "context"

// TraceContext holds optional W3C Trace Context headers propagated across Wire 2 calls.
type TraceContext struct {
	Traceparent string
	Tracestate  string
}

type traceContextKey struct{}

// WithTraceContext returns a child context carrying tc.
func WithTraceContext(ctx context.Context, tc TraceContext) context.Context {
	return context.WithValue(ctx, traceContextKey{}, tc)
}

// TraceContextFrom retrieves the ambient TraceContext from ctx, if present.
func TraceContextFrom(ctx context.Context) (TraceContext, bool) {
	tc, ok := ctx.Value(traceContextKey{}).(TraceContext)
	return tc, ok
}

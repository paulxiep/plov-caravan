package caravanrpc

import "net/http"

// WithTestHandlerWrapper wraps the standalone listener's HTTP handler for
// instrumentation in white-box / socket tests.
func WithTestHandlerWrapper(wrap func(http.Handler) http.Handler) ServeOption {
	return func(o *serveOptions) {
		o.testWrap = wrap
	}
}

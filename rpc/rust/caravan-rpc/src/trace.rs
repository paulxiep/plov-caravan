//! W3C Trace Context (`traceparent` and `tracestate`) ambient propagation.
//!
//! Server handlers bind incoming `traceparent` / `tracestate` headers into
//! ambient context (via `tokio::task_local!` for async handlers and a
//! thread-local RAII guard for sync handlers). Outbound client dispatch reads
//! [`current_trace_context`] and forwards non-empty headers automatically.

use std::cell::RefCell;

/// W3C Trace Context headers carried across Wire 2 RPC hops.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct TraceContext {
    pub traceparent: String,
    pub tracestate: String,
}

impl TraceContext {
    pub fn new(traceparent: impl Into<String>, tracestate: impl Into<String>) -> Self {
        Self {
            traceparent: traceparent.into(),
            tracestate: tracestate.into(),
        }
    }

    pub fn is_empty(&self) -> bool {
        self.traceparent.is_empty() && self.tracestate.is_empty()
    }
}

#[cfg(any(feature = "client", feature = "server"))]
tokio::task_local! {
    static ASYNC_TRACE_CTX: TraceContext;
}

thread_local! {
    static SYNC_TRACE_CTX: RefCell<Option<TraceContext>> = const { RefCell::new(None) };
}

struct SyncTraceGuard {
    previous: Option<TraceContext>,
}

impl Drop for SyncTraceGuard {
    fn drop(&mut self) {
        SYNC_TRACE_CTX.with(|cell| {
            *cell.borrow_mut() = self.previous.take();
        });
    }
}

/// Return the ambient W3C trace context for the current async task or thread.
pub fn current_trace_context() -> TraceContext {
    #[cfg(any(feature = "client", feature = "server"))]
    if let Ok(tc) = ASYNC_TRACE_CTX.try_with(Clone::clone) {
        return tc;
    }
    SYNC_TRACE_CTX.with(|cell| cell.borrow().clone().unwrap_or_default())
}

/// Run synchronous closure `f` with `tc` bound as the ambient trace context.
/// Restores any previous trace context even if `f` panics.
pub fn with_trace_context<F, R>(tc: TraceContext, f: F) -> R
where
    F: FnOnce() -> R,
{
    let previous = SYNC_TRACE_CTX.with(|cell| cell.borrow_mut().replace(tc));
    let _guard = SyncTraceGuard { previous };
    f()
}

/// Run async future `fut` with `tc` bound as the ambient trace context across
/// `.await` points.
#[cfg(any(feature = "client", feature = "server"))]
pub async fn with_trace_context_async<F>(tc: TraceContext, fut: F) -> F::Output
where
    F: std::future::Future,
{
    ASYNC_TRACE_CTX.scope(tc, fut).await
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn sync_trace_context_restores_on_exit_and_panic() {
        assert_eq!(current_trace_context(), TraceContext::default());
        let outer = TraceContext::new("00-aaa-bbb-01", "k=v");
        let inner = TraceContext::new("00-ccc-ddd-01", "x=y");
        with_trace_context(outer.clone(), || {
            assert_eq!(current_trace_context(), outer);
            let _ = std::panic::catch_unwind(|| {
                with_trace_context(inner.clone(), || {
                    assert_eq!(current_trace_context(), inner);
                    panic!("boom");
                });
            });
            assert_eq!(current_trace_context(), outer);
        });
        assert_eq!(current_trace_context(), TraceContext::default());
    }
}

package common

import (
	"context"
	"net/http"
	"sync"
)

type contextKey int

var (
	httpHost     contextKey = 1
	waitGroupKey contextKey = 2
)

// CtxFromRequest returns a context with information populated from the request
func CtxFromRequest(r *http.Request) context.Context {
	return context.WithValue(r.Context(), httpHost, r.Host)
}

// CtxHost returns the host from the context
func CtxHost(ctx context.Context) string {
	return ctx.Value(httpHost).(string)
}

// CtxFromRequestMiddleware returns a middleware that populates the context with
// information from the request
func CtxFromRequestMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(CtxFromRequest(r)))
	})
}

type waitGroupContext struct {
	wg     *sync.WaitGroup
	parent context.Context
}

// CtxWithWaitGroup returns a new context with the provided WaitGroup and
// records ctx as the parent lifecycle context for background tasks.
func CtxWithWaitGroup(ctx context.Context, wg *sync.WaitGroup) context.Context {
	if wg == nil {
		return context.WithValue(ctx, waitGroupKey, waitGroupContext{})
	}
	return context.WithValue(ctx, waitGroupKey, waitGroupContext{
		wg:     wg,
		parent: ctx,
	})
}

// CtxWaitGroup returns the WaitGroup stored in the context, if any.
func CtxWaitGroup(ctx context.Context) *sync.WaitGroup {
	if data, ok := ctx.Value(waitGroupKey).(waitGroupContext); ok {
		return data.wg
	}
	return nil
}

// CtxWaitGroupParent returns the parent context captured when CtxWithWaitGroup
// was called, if any.
func CtxWaitGroupParent(ctx context.Context) context.Context {
	if data, ok := ctx.Value(waitGroupKey).(waitGroupContext); ok {
		return data.parent
	}
	return nil
}

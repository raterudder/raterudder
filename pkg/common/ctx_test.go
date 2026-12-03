package common

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestCtxFromRequest(t *testing.T) {
	t.Run("sets host in context", func(t *testing.T) {
		host := "example.com"
		req := httptest.NewRequest("GET", "http://"+host, nil)

		ctx := CtxFromRequest(req)

		assert.Equal(t, host, CtxHost(ctx))
	})
}

func TestCtxHost(t *testing.T) {
	t.Run("panics when host is missing", func(t *testing.T) {
		assert.Panics(t, func() {
			CtxHost(context.Background())
		})
	})
}

func TestCtxFromRequestMiddleware(t *testing.T) {
	t.Run("injects host into handler context", func(t *testing.T) {
		host := "test-host.local"
		req := httptest.NewRequest("GET", "http://"+host, nil)
		rr := httptest.NewRecorder()

		var capturedHost string
		nextHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			capturedHost = CtxHost(r.Context())
			w.WriteHeader(http.StatusOK)
		})

		middleware := CtxFromRequestMiddleware(nextHandler)
		middleware.ServeHTTP(rr, req)

		assert.Equal(t, http.StatusOK, rr.Code)
		assert.Equal(t, host, capturedHost)
	})
}

func TestCtxWithWaitGroup(t *testing.T) {
	t.Run("stores waitgroup and parent context across child cancellation", func(t *testing.T) {
		parentCtx, cancelParent := context.WithCancel(context.Background())
		defer cancelParent()

		var wg sync.WaitGroup
		ctx := CtxWithWaitGroup(parentCtx, &wg)
		childCtx, cancelChild := context.WithTimeout(ctx, 10*time.Millisecond)
		cancelChild()

		assert.Same(t, &wg, CtxWaitGroup(childCtx))
		if assert.NotNil(t, CtxWaitGroupParent(childCtx)) {
			assert.NoError(t, CtxWaitGroupParent(childCtx).Err())
		}

		cancelParent()
		assert.ErrorIs(t, CtxWaitGroupParent(childCtx).Err(), context.Canceled)
	})

	t.Run("handles nil waitgroup", func(t *testing.T) {
		ctx := CtxWithWaitGroup(context.Background(), nil)
		assert.Nil(t, CtxWaitGroup(ctx))
		assert.Nil(t, CtxWaitGroupParent(ctx))
	})
}

func TestCtxWaitGroup(t *testing.T) {
	t.Run("returns nil when unset", func(t *testing.T) {
		assert.Nil(t, CtxWaitGroup(context.Background()))
	})
}

func TestCtxWaitGroupParent(t *testing.T) {
	t.Run("returns nil when unset", func(t *testing.T) {
		assert.Nil(t, CtxWaitGroupParent(context.Background()))
	})
}

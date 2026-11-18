package server

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// limiter is a token bucket: capacity perMinute, refilled at perMinute/60 per second.
type limiter struct {
	mu       sync.Mutex
	capacity float64
	perSec   float64
	tokens   float64
	last     time.Time
	now      func() time.Time
}

func newLimiter(perMinute int, now func() time.Time) *limiter {
	return &limiter{
		capacity: float64(perMinute),
		perSec:   float64(perMinute) / 60,
		tokens:   float64(perMinute),
		last:     now(),
		now:      now,
	}
}

// Allow consumes one token if available.
func (l *limiter) Allow() bool { return l.AllowN(1) }

// AllowN consumes n tokens if all are available, and none otherwise. n is
// capped at the bucket's capacity, so an expensive call is slow to repeat
// but never impossible.
func (l *limiter) AllowN(n int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	cost := min(float64(max(n, 1)), l.capacity)
	now := l.now()
	l.tokens = min(l.capacity, l.tokens+now.Sub(l.last).Seconds()*l.perSec)
	l.last = now
	if l.tokens < cost {
		return false
	}
	l.tokens -= cost
	return true
}

// rateLimitMiddleware puts tools/call and resources/read (both hit the target
// database) on one shared budget; cost says how many tokens a request takes
// (one per query it runs). Over the limit, a tool call gets a tool error, so
// stdio and HTTP clients see the same thing; a resource read has no
// error-result shape, so it gets a protocol error. Listing methods are free.
func rateLimitMiddleware(l *limiter, cost func(mcp.Request) int) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method != "tools/call" && method != "resources/read" {
				return next(ctx, method, req)
			}
			if l.AllowN(cost(req)) {
				return next(ctx, method, req)
			}
			msg := fmt.Sprintf("%s: more than %d tool calls and resource reads per minute; retry later", reasonRateLimited, int(l.capacity))
			if method == "tools/call" {
				callInfoFrom(ctx).setBlocked(reasonRateLimited)
				return toolError(msg), nil
			}
			return nil, errors.New(msg)
		}
	}
}

// BearerAuth requires "Authorization: Bearer <token>" on every request,
// compared in constant time.
func BearerAuth(token string, next http.Handler) http.Handler {
	want := []byte(token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scheme, got, ok := strings.Cut(r.Header.Get("Authorization"), " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") || subtle.ConstantTimeCompare([]byte(strings.TrimSpace(got)), want) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="mcp-sqlite-guard"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// HTTPHandler mounts the MCP Streamable HTTP endpoint at /mcp behind bearer auth.
func HTTPHandler(srv *mcp.Server, token string) http.Handler {
	mcpHandler := mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{SessionTimeout: 30 * time.Minute},
	)
	mux := http.NewServeMux()
	mux.Handle("/mcp", BearerAuth(token, mcpHandler))
	return mux
}

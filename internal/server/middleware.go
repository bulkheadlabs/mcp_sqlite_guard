package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bulkheadlabs/guardkit/ratelimit"
	"github.com/bulkheadlabs/guardkit/tokenauth"
)

// rateKey is the limiter key: one budget for the whole server.
const rateKey = ""

// rateLimitMiddleware puts tools/call and resources/read (both hit the target
// database) on one shared budget; cost says how many tokens a request takes
// (one per query it runs). Over the limit, a tool call gets a tool error, so
// stdio and HTTP clients see the same thing; a resource read has no
// error-result shape, so it gets a protocol error. Listing methods are free.
func rateLimitMiddleware(l *ratelimit.Limiter, cost func(mcp.Request) int) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method != "tools/call" && method != "resources/read" {
				return next(ctx, method, req)
			}
			if l.AllowN(rateKey, cost(req)) {
				return next(ctx, method, req)
			}
			msg := fmt.Sprintf("%s: more than %d tool calls and resource reads per minute; retry later", reasonRateLimited, l.PerMinute())
			if method == "tools/call" {
				callInfoFrom(ctx).setBlocked(reasonRateLimited)
				return toolError(msg), nil
			}
			return nil, errors.New(msg)
		}
	}
}

// BearerAuth requires "Authorization: Bearer <token>" on every request,
// compared in constant time. An empty token is an error.
func BearerAuth(token string, next http.Handler) (http.Handler, error) {
	var tokens tokenauth.Set[struct{}]
	if err := tokens.Add(token, struct{}{}); err != nil {
		return nil, fmt.Errorf("bearer auth: %w", err)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok, ok := tokenauth.BearerToken(r.Header.Get("Authorization"))
		if ok {
			_, ok = tokens.Lookup(tok)
		}
		if !ok {
			w.Header().Set("WWW-Authenticate", `Bearer realm="mcp-sqlite-guard"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	}), nil
}

// HTTPHandler mounts the MCP Streamable HTTP endpoint at /mcp behind bearer
// auth. An empty token is an error.
func HTTPHandler(srv *mcp.Server, token string) (http.Handler, error) {
	mcpHandler := mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{SessionTimeout: 30 * time.Minute},
	)
	auth, err := BearerAuth(token, mcpHandler)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", auth)
	return mux, nil
}

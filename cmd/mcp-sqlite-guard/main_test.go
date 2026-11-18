package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/velocebackend/mcp_sqlite_guard/internal/testutil"
)

const testToken = "test-token-123"

func writeConfig(t *testing.T, transport string, tables ...string) string {
	t.Helper()
	if len(tables) == 0 {
		tables = []string{"jobs", "dead_letters"}
	}
	dbPath := filepath.ToSlash(testutil.NewFixtureDB(t))
	body := "server:\n  transport: " + transport + "\n  http_addr: \"127.0.0.1:0\"\n" +
		"database:\n  target_db_path: \"" + dbPath + "\"\n  allowed_tables: [" + strings.Join(tables, ", ") + "]\n" +
		"  masked_columns: [jobs.ingest_secret]\n"
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// syncBuffer is a goroutine-safe log sink.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func testEnv(getenv func(string) string) (runEnv, *syncBuffer) {
	logs := &syncBuffer{}
	return runEnv{
		getenv: getenv,
		stdin:  io.NopCloser(strings.NewReader("")),
		stdout: nopWriteCloser{io.Discard},
		stderr: logs,
		logger: slog.New(slog.NewTextHandler(logs, nil)),
	}, logs
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }

func tokenEnv(name string) string {
	if name == "MCP_AUTH_TOKEN" {
		return testToken
	}
	return ""
}

type bearerTransport struct{ token string }

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

func TestHTTPEndToEnd(t *testing.T) {
	cfgPath := writeConfig(t, "http")
	env, logs := testEnv(tokenEnv)
	addrCh := make(chan net.Addr, 1)
	env.onListen = func(a net.Addr) { addrCh <- a }

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, []string{"-config", cfgPath}, env) }()

	var addr net.Addr
	select {
	case addr = <-addrCh:
	case err := <-done:
		t.Fatalf("run exited early: %v\nlogs:\n%s", err, logs.b.String())
	case <-time.After(10 * time.Second):
		t.Fatal("server did not start")
	}
	endpoint := "http://" + addr.String() + "/mcp"

	// Unauthenticated request is rejected before reaching MCP.
	resp, err := http.Post(endpoint, "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", resp.StatusCode)
	}

	// Authorized MCP client can initialize and call a tool.
	client := mcp.NewClient(&mcp.Implementation{Name: "remote-agent", Version: "v0"}, nil)
	cs, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   endpoint,
		HTTPClient: &http.Client{Transport: bearerTransport{testToken}},
	}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "list_tables"})
	if err != nil || res.IsError {
		t.Fatalf("list_tables over HTTP: err=%v res=%+v", err, res)
	}
	cs.Close()

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run returned %v after shutdown, want nil", err)
		}
	case <-time.After(shutdownTimeout + 2*time.Second):
		t.Fatal("server did not shut down in time")
	}
}

func TestHTTPRefusesToStartWithoutToken(t *testing.T) {
	cfgPath := writeConfig(t, "http")
	env, _ := testEnv(func(string) string { return "" })
	env.onListen = func(net.Addr) { t.Error("must not listen without a token") }
	err := run(context.Background(), []string{"-config", cfgPath}, env)
	if err == nil || !strings.Contains(err.Error(), "MCP_AUTH_TOKEN") {
		t.Fatalf("want error naming MCP_AUTH_TOKEN, got %v", err)
	}
}

func TestTransportFlagOverridesConfig(t *testing.T) {
	cfgPath := writeConfig(t, "stdio")
	env, _ := testEnv(func(string) string { return "" })
	// HTTP selected by the flag => fails on the missing token, proving the override.
	err := run(context.Background(), []string{"-config", cfgPath, "-transport", "http"}, env)
	if err == nil || !strings.Contains(err.Error(), "bearer token") {
		t.Fatalf("want missing-token error from http transport, got %v", err)
	}
	if err := run(context.Background(), []string{"-config", cfgPath, "-transport", "grpc"}, env); err == nil {
		t.Fatal("invalid -transport must fail")
	}
}

func TestVersionPrintsToStdout(t *testing.T) {
	env, logs := testEnv(nil)
	var out bytes.Buffer
	env.stdout = nopWriteCloser{&out}
	if err := run(context.Background(), []string{"-version"}, env); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != version {
		t.Fatalf("stdout = %q, want %q (stderr: %q)", out.String(), version, logs.b.String())
	}
}

func TestStartupFailsOnPolicyMismatch(t *testing.T) {
	cfgPath := writeConfig(t, "stdio", "jobs", "jobz")
	env, _ := testEnv(func(string) string { return "" })
	err := run(context.Background(), []string{"-config", cfgPath}, env)
	if err == nil || !strings.Contains(err.Error(), "jobz") {
		t.Fatalf("want error naming jobz, got %v", err)
	}
}

func TestStdioEndToEnd(t *testing.T) {
	cfgPath := writeConfig(t, "stdio")
	env, logs := testEnv(nil)

	serverIn, clientOut := io.Pipe()
	clientIn, serverOut := io.Pipe()
	env.stdin, env.stdout = serverIn, serverOut

	ctx := context.Background()
	done := make(chan error, 1)
	go func() { done <- run(ctx, []string{"-config", cfgPath}, env) }()

	client := mcp.NewClient(&mcp.Implementation{Name: "claude-desktop", Version: "v0"}, nil)
	cs, err := client.Connect(ctx, &mcp.IOTransport{Reader: clientIn, Writer: clientOut}, nil)
	if err != nil {
		t.Fatalf("connect over stdio: %v\nlogs:\n%s", err, logs.b.String())
	}
	tools, err := cs.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 1 {
		t.Fatalf("tools/list: %v %+v", err, tools)
	}
	if _, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: "sqlite://schema"}); err != nil {
		t.Fatalf("read schema over stdio: %v", err)
	}
	cs.Close()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run returned %v when client disconnected, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stdio server did not exit after client disconnect")
	}
	if !strings.Contains(logs.b.String(), "starting") {
		t.Errorf("startup log should go to the stderr logger, got:\n%s", logs.b.String())
	}
}

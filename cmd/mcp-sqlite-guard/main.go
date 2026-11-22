// Command mcp-sqlite-guard exposes a local SQLite database to MCP clients
// with strict read-only, allowlist and masking policies.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bulkheadlabs/mcp_sqlite_guard/internal/audit"
	"github.com/bulkheadlabs/mcp_sqlite_guard/internal/config"
	"github.com/bulkheadlabs/mcp_sqlite_guard/internal/server"
	"github.com/bulkheadlabs/mcp_sqlite_guard/internal/sqlitedb"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

const shutdownTimeout = 5 * time.Second

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil)) // stdout belongs to the stdio transport
	err := run(ctx, os.Args[1:], runEnv{
		getenv: os.Getenv,
		stdin:  os.Stdin,
		stdout: os.Stdout,
		stderr: os.Stderr,
		logger: logger,
	})
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		logger.Error("fatal", "err", err)
		os.Exit(1)
	}
}

// runEnv carries the process environment so run can be tested in-process.
type runEnv struct {
	getenv   func(string) string
	stdin    io.ReadCloser
	stdout   io.WriteCloser
	stderr   io.Writer
	logger   *slog.Logger
	onListen func(net.Addr) // test hook: called once the HTTP listener is bound
}

func run(ctx context.Context, args []string, env runEnv) error {
	fs := flag.NewFlagSet("mcp-sqlite-guard", flag.ContinueOnError)
	fs.SetOutput(env.stderr)
	configPath := fs.String("config", "config.yaml", "path to config.yaml")
	transport := fs.String("transport", "", `override server.transport ("stdio" or "http")`)
	showVersion := fs.Bool("version", false, "print version and exit")
	verifyAudit := fs.Bool("verify-audit", false, "verify the audit ledger's hash chain and exit (non-zero if broken)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *showVersion {
		fmt.Fprintln(env.stdout, version)
		return nil
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}
	if *transport != "" {
		if err := cfg.SetTransport(*transport); err != nil {
			return fmt.Errorf("-transport: %w", err)
		}
	}

	if *verifyAudit {
		return runVerifyAudit(ctx, cfg.Server.AuditDBPath, env)
	}
	if err := audit.CheckSeparate(cfg.Server.AuditDBPath, cfg.Database.TargetDBPath); err != nil {
		return err
	}

	// Resolve the bearer token before touching the database or any port.
	var token string
	if cfg.Server.Transport == config.TransportHTTP {
		token = strings.TrimSpace(env.getenv(cfg.Server.BearerTokenEnv))
		if token == "" {
			return fmt.Errorf("http transport requires a bearer token: environment variable %s is empty", cfg.Server.BearerTokenEnv)
		}
	}

	db, err := sqlitedb.OpenReadOnly(ctx, cfg.Database.TargetDBPath, time.Second)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := db.VerifyPolicy(ctx, cfg.Database.AllowedTables, cfg.Database.MaskedColumns); err != nil {
		return fmt.Errorf("policy does not match target database: %w", err)
	}

	ledger, err := audit.Open(ctx, cfg.Server.AuditDBPath)
	if err != nil {
		return err
	}
	defer closeLedger(ledger, env.logger)

	srv, err := server.New(ctx, server.Options{Config: cfg, DB: db, Audit: ledger, Logger: env.logger, Version: version})
	if err != nil {
		return err
	}
	env.logger.Info("starting", "version", version, "transport", cfg.Server.Transport,
		"target_db", cfg.Database.TargetDBPath, "allowed_tables", cfg.Database.AllowedTables,
		"audit_db", cfg.Server.AuditDBPath)

	if cfg.Server.Transport == config.TransportStdio {
		return runStdio(ctx, srv, env)
	}
	return runHTTP(ctx, srv, cfg.Server.HTTPAddr, token, env)
}

// runVerifyAudit walks the ledger's hash chain and reports on stdout.
func runVerifyAudit(ctx context.Context, path string, env runEnv) error {
	n, head, err := audit.Verify(ctx, path)
	if err != nil {
		var broken *audit.BrokenLinkError
		if errors.As(err, &broken) {
			fmt.Fprintf(env.stdout, "audit ledger %s: BROKEN at row %d after %d verified rows: %s\n", path, broken.ID, n, broken.Reason)
		}
		return err
	}
	fmt.Fprintf(env.stdout, "audit ledger %s: OK, %d rows verified, head %s\n", path, n, head)
	return nil
}

// closeLedger logs the chain head, so it can be anchored elsewhere, and
// closes the ledger.
func closeLedger(l *audit.Ledger, logger *slog.Logger) {
	if id, head, err := l.Head(context.Background()); err == nil {
		logger.Info("audit ledger head", "row", id, "hash", head)
	}
	if err := l.Close(); err != nil {
		logger.Warn("close audit ledger", "err", err)
	}
}

func runStdio(ctx context.Context, srv *mcp.Server, env runEnv) error {
	err := srv.Run(ctx, &mcp.IOTransport{Reader: env.stdin, Writer: env.stdout})
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, io.EOF) || errors.Is(err, mcp.ErrConnectionClosed) {
		env.logger.Info("stdio session ended")
		return nil
	}
	return err
}

func runHTTP(ctx context.Context, srv *mcp.Server, addr, token string, env runEnv) error {
	handler, err := server.HTTPHandler(srv, token)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", addr, err)
	}
	httpSrv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	env.logger.Info("listening", "addr", ln.Addr().String(), "endpoint", "/mcp")
	if env.onListen != nil {
		env.onListen(ln.Addr())
	}

	serveErr := make(chan error, 1)
	go func() { serveErr <- httpSrv.Serve(ln) }()

	select {
	case err := <-serveErr:
		return fmt.Errorf("http server: %w", err)
	case <-ctx.Done():
	}

	env.logger.Info("shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := httpSrv.Shutdown(sctx); err != nil {
		// Long-lived SSE streams can outlive the grace period; force-close them.
		env.logger.Warn("graceful shutdown timed out, closing connections", "err", err)
		httpSrv.Close()
	}
	return nil
}

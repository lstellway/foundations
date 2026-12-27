// Command pm-server serves the pm API over gRPC, gRPC-Web, Connect
// (HTTP/JSON) and MCP, all on one port.
//
//	pm-server -addr localhost:8080 -db pm.db
//
// Without -db, data is kept in memory and lost on exit.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lstellway/foundations/apps/pm/internal/mcptools"
	"github.com/lstellway/foundations/apps/pm/internal/service"
	"github.com/lstellway/foundations/apps/pm/internal/storage"
	"github.com/lstellway/foundations/apps/pm/internal/storage/memory"
	"github.com/lstellway/foundations/apps/pm/internal/storage/sqlite"
	"github.com/lstellway/foundations/gen/pm/v1/pmv1connect"
	"github.com/lstellway/foundations/platform/connectx"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if err := run(); err != nil {
		slog.Error("pm-server failed", "error", err)
		os.Exit(1)
	}
}

func run() error {
	addr := flag.String("addr", "localhost:8080", "address to listen on")
	dbPath := flag.String("db", "", "SQLite database file; empty keeps data in memory")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	store, closeStore, err := openStore(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer closeStore()

	var protocols http.Protocols
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true) // gRPC needs HTTP/2; this allows it without TLS.
	server := &http.Server{
		Addr:              *addr,
		Handler:           newHandler(service.NewProjects(store), service.NewIssues(store)),
		Protocols:         &protocols,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errc := make(chan error, 1)
	go func() {
		slog.Info("listening", "addr", *addr, "storage", storageName(*dbPath), "version", version)
		errc <- server.ListenAndServe()
	}()

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		slog.Info("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			return err
		}
		if err := <-errc; !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
}

// newHandler mounts every protocol on one mux. Each protocol is an adapter
// over the same service; none of them contains business rules.
func newHandler(projects *service.Projects, issues *service.Issues) http.Handler {
	mux := http.NewServeMux()

	// gRPC, gRPC-Web and Connect (HTTP/JSON).
	opts := connect.WithInterceptors(connectx.ErrorInterceptor())
	mux.Handle(pmv1connect.NewProjectServiceHandler(projects, opts))
	mux.Handle(pmv1connect.NewIssueServiceHandler(issues, opts))

	// MCP over streamable HTTP.
	mcpServer := mcp.NewServer(&mcp.Implementation{Name: "pm", Version: version}, nil)
	mcptools.Register(mcpServer, projects, issues)
	mux.Handle("/mcp", mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return mcpServer }, nil,
	))

	return mux
}

func openStore(ctx context.Context, path string) (storage.Store, func(), error) {
	if path == "" {
		return memory.New(), func() {}, nil
	}
	store, err := sqlite.Open(ctx, path)
	if err != nil {
		return nil, nil, fmt.Errorf("open storage: %w", err)
	}
	return store, func() { store.Close() }, nil
}

func storageName(path string) string {
	if path == "" {
		return "memory"
	}
	return "sqlite:" + path
}

// Compile-time checks that the services implement the generated API.
var (
	_ pmv1connect.ProjectServiceHandler = (*service.Projects)(nil)
	_ pmv1connect.IssueServiceHandler   = (*service.Issues)(nil)
)

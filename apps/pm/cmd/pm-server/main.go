// Command pm-server serves the pm API, and the accounts API it shares with
// other apps, over gRPC, gRPC-Web, Connect (HTTP/JSON) and MCP, all on one
// port. It also has commands to set up users and API keys.
//
//	pm-server -addr localhost:8080 -db pm.db
//	pm-server create-user -db pm.db -email you@example.com -name "Your Name" -admin
//	pm-server create-key -db pm.db -email you@example.com -name "Laptop"
//	pm-server adopt-projects -db pm.db -workspace workspaces/...
//
// Without -db, the server keeps data in memory, loses it on exit, and
// creates an admin and API key to try it with.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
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
	accountsv1 "github.com/lstellway/foundations/gen/accounts/v1"
	"github.com/lstellway/foundations/gen/accounts/v1/accountsv1connect"
	"github.com/lstellway/foundations/gen/pm/v1/pmv1connect"
	"github.com/lstellway/foundations/platform/accounts"
	accountsmcp "github.com/lstellway/foundations/platform/accounts/mcptools"
	accountsstorage "github.com/lstellway/foundations/platform/accounts/storage"
	accountsmemory "github.com/lstellway/foundations/platform/accounts/storage/memory"
	accountssqlite "github.com/lstellway/foundations/platform/accounts/storage/sqlite"
	"github.com/lstellway/foundations/platform/auth"
	"github.com/lstellway/foundations/platform/connectx"
	"github.com/lstellway/foundations/platform/mcpx"
	"github.com/lstellway/foundations/platform/memdb"
	"github.com/lstellway/foundations/platform/pagination"
	"github.com/lstellway/foundations/platform/sqlitedb"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		slog.Error("pm-server failed", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout io.Writer) error {
	command := "serve"
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		command, args = args[0], args[1:]
	}
	switch command {
	case "serve":
		return serve(ctx, args)
	case "create-user":
		return createUser(ctx, args, stdout)
	case "create-key":
		return createKey(ctx, args, stdout)
	case "adopt-projects":
		return adoptProjects(ctx, args, stdout)
	default:
		return fmt.Errorf("unknown command %q; want serve, create-user, create-key or adopt-projects", command)
	}
}

// app is the pm app with its layers wired together.
type app struct {
	accounts *accounts.Service
	projects *service.Projects
	issues   *service.Issues
	sqlite   *sqlite.Store // nil when data is in memory
	close    func()
}

// openApp opens the database at dbPath, or keeps data in memory if dbPath
// is empty. The pm and accounts stores share it, so units of work span both.
func openApp(ctx context.Context, dbPath string) (*app, error) {
	if dbPath == "" {
		db := new(memdb.DB)
		// Page tokens last as long as the data: until the process exits.
		return newApp(memory.New(db), accountsmemory.New(db), nil, pagination.NewKey(), func() {})
	}
	db, err := sqlitedb.Open(dbPath)
	if err != nil {
		return nil, err
	}
	store, err := sqlite.New(ctx, db)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("open pm storage: %w", err)
	}
	accountsStore, err := accountssqlite.New(ctx, db)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("open accounts storage: %w", err)
	}
	// Kept in the database, so page tokens survive a restart.
	pageKey, err := db.Secret(ctx, "page_tokens", pagination.KeySize)
	if err != nil {
		db.Close()
		return nil, err
	}
	a, err := newApp(store, accountsStore, store, pageKey, func() { db.Close() })
	if err != nil {
		db.Close()
		return nil, err
	}
	return a, nil
}

func newApp(store storage.Store, accountsStore accountsstorage.Store, sqliteStore *sqlite.Store, pageKey []byte, close func()) (*app, error) {
	pager, err := pagination.NewPager(pageKey)
	if err != nil {
		return nil, err
	}
	acc := accounts.New(accountsStore, pager, service.NewContent(store))
	return &app{
		accounts: acc,
		projects: service.NewProjects(store, acc, pager),
		issues:   service.NewIssues(store, acc, pager),
		sqlite:   sqliteStore,
		close:    close,
	}, nil
}

func serve(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := flags.String("addr", "localhost:8080", "address to listen on")
	dbPath := flags.String("db", "", "SQLite database file; empty keeps data in memory")
	if err := flags.Parse(args); err != nil {
		return err
	}

	a, err := openApp(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer a.close()
	if err := a.greet(ctx, *dbPath); err != nil {
		return err
	}

	var protocols http.Protocols
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true) // gRPC needs HTTP/2; this allows it without TLS.
	server := &http.Server{
		Addr:              *addr,
		Handler:           newHandler(a),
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

// greet tells whoever starts the server what to do next: try it with a
// throwaway admin when data is in memory, create the first admin, or move
// projects from before workspaces into one.
func (a *app) greet(ctx context.Context, dbPath string) error {
	sys := auth.NewContext(ctx, auth.SystemCaller)
	if dbPath == "" {
		secret, err := a.createDevAdmin(sys)
		if err != nil {
			return err
		}
		slog.Warn("data is in memory and lost on exit; created an admin to try it with",
			"email", devAdminEmail, "api_key", secret)
		return nil
	}
	users, err := a.accounts.ListUsers(sys, &accountsv1.ListUsersRequest{PageSize: 1})
	if err != nil {
		return err
	}
	if len(users.GetUsers()) == 0 {
		slog.Warn("there are no users yet; create the first admin with: " +
			`pm-server create-user -db ` + dbPath + ` -email you@example.com -name "Your Name" -admin`)
	}
	n, err := a.sqlite.CountLegacyProjects(ctx)
	if err != nil {
		return err
	}
	if n > 0 {
		slog.Warn(fmt.Sprintf("found %s from before workspaces, out of reach; move them into a workspace with: "+
			"pm-server adopt-projects -db %s -workspace workspaces/...", projects(n), dbPath))
	}
	return nil
}

const devAdminEmail = "admin@localhost"

// createDevAdmin creates an admin and an API key for them, and returns the
// key's secret.
func (a *app) createDevAdmin(sys context.Context) (string, error) {
	user, err := a.accounts.CreateUser(sys, &accountsv1.CreateUserRequest{
		User: &accountsv1.User{DisplayName: "Admin", Email: devAdminEmail, Admin: true},
	})
	if err != nil {
		return "", err
	}
	key, err := a.accounts.CreateApiKey(sys, &accountsv1.CreateApiKeyRequest{
		Parent: user.GetUser().GetName(), ApiKey: &accountsv1.ApiKey{DisplayName: "Development"},
	})
	if err != nil {
		return "", err
	}
	return key.GetSecret(), nil
}

// newHandler mounts every protocol on one mux. Each protocol is an adapter
// over the same services; none of them contains business rules.
func newHandler(a *app) http.Handler {
	// gRPC, gRPC-Web and Connect (HTTP/JSON). The auth middleware passes
	// each request's credentials on to the services, which decide.
	rpc := http.NewServeMux()
	opts := connect.WithInterceptors(connectx.ErrorInterceptor())
	rpc.Handle(accountsv1connect.NewUserServiceHandler(a.accounts, opts))
	rpc.Handle(accountsv1connect.NewWorkspaceServiceHandler(a.accounts, opts))
	rpc.Handle(accountsv1connect.NewApiKeyServiceHandler(a.accounts, opts))
	rpc.Handle(pmv1connect.NewProjectServiceHandler(a.projects, opts))
	rpc.Handle(pmv1connect.NewIssueServiceHandler(a.issues, opts))

	// MCP over streamable HTTP, which needs a valid API key to connect.
	mcpServer := mcp.NewServer(&mcp.Implementation{Name: "pm", Version: version}, nil)
	accountsmcp.Register(mcpServer, a.accounts)
	mcptools.Register(mcpServer, a.projects, a.issues)
	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return mcpServer }, nil)

	mux := http.NewServeMux()
	mux.Handle("/", auth.Middleware(a.accounts)(rpc))
	mux.Handle("/mcp", mcpx.RequireAuth(a.accounts, mcpHandler))
	return mux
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

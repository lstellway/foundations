// Command pm-server serves the pm API, and the accounts API it shares with
// other apps, over gRPC, gRPC-Web, Connect (HTTP/JSON) and MCP, plus pages
// to sign in from a browser, all on one port. It also has commands to set
// up users, password links and API keys.
//
//	pm-server -addr localhost:8080 -db pm.db -url https://pm.example.com
//	pm-server create-user -db pm.db -email you@example.com -name "Your Name" -admin
//	pm-server create-key -db pm.db -email you@example.com -name "Laptop"
//	pm-server password-link -db pm.db -email you@example.com -url https://pm.example.com
//	pm-server adopt-projects -db pm.db -workspace workspaces/...
//
// Every flag can also be set by an environment variable: PM_ and the
// flag's name in upper case, with dashes as underscores, such as PM_DB or
// PM_CLIENT_IP_HEADER. A flag on the command line wins.
//
// When the database has no users, the server logs a one-time link to
// create the first admin. Without -db, the server keeps data in memory,
// loses it on exit, and creates an admin, with a password and an API key,
// to try it with.
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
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
	"github.com/lstellway/foundations/platform/accounts/pages"
	accountsstorage "github.com/lstellway/foundations/platform/accounts/storage"
	accountsmemory "github.com/lstellway/foundations/platform/accounts/storage/memory"
	accountssqlite "github.com/lstellway/foundations/platform/accounts/storage/sqlite"
	"github.com/lstellway/foundations/platform/auth"
	"github.com/lstellway/foundations/platform/connectx"
	"github.com/lstellway/foundations/platform/flagenv"
	"github.com/lstellway/foundations/platform/mcpx"
	"github.com/lstellway/foundations/platform/memdb"
	"github.com/lstellway/foundations/platform/pagination"
	"github.com/lstellway/foundations/platform/sqlitedb"
	"github.com/lstellway/foundations/platform/web"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout, os.LookupEnv); err != nil {
		slog.Error("pm-server failed", "error", err)
		os.Exit(1)
	}
}

// envPrefix starts the name of every environment variable that sets a flag.
const envPrefix = "PM_"

// lookupEnv finds an environment variable, like os.LookupEnv.
type lookupEnv func(string) (string, bool)

func run(ctx context.Context, args []string, stdout io.Writer, env lookupEnv) error {
	command := "serve"
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		command, args = args[0], args[1:]
	}
	switch command {
	case "serve":
		return serve(ctx, args, env)
	case "create-user":
		return createUser(ctx, args, stdout, env)
	case "create-key":
		return createKey(ctx, args, stdout, env)
	case "password-link":
		return passwordLink(ctx, args, stdout, env)
	case "adopt-projects":
		return adoptProjects(ctx, args, stdout, env)
	default:
		return fmt.Errorf("unknown command %q; want serve, create-user, create-key, password-link or adopt-projects", command)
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
// cfg is how people sign in.
func openApp(ctx context.Context, dbPath string, cfg accounts.Config) (*app, error) {
	if dbPath == "" {
		db := new(memdb.DB)
		// Page tokens last as long as the data: until the process exits.
		return newApp(memory.New(db), accountsmemory.New(db), nil, pagination.NewKey(), cfg, func() {})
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
	a, err := newApp(store, accountsStore, store, pageKey, cfg, func() { db.Close() })
	if err != nil {
		db.Close()
		return nil, err
	}
	return a, nil
}

func newApp(store storage.Store, accountsStore accountsstorage.Store, sqliteStore *sqlite.Store, pageKey []byte, cfg accounts.Config, close func()) (*app, error) {
	pager, err := pagination.NewPager(pageKey)
	if err != nil {
		return nil, err
	}
	acc := accounts.New(accountsStore, pager, cfg, service.NewContent(store))
	return &app{
		accounts: acc,
		projects: service.NewProjects(store, acc, pager),
		issues:   service.NewIssues(store, acc, pager),
		sqlite:   sqliteStore,
		close:    close,
	}, nil
}

// serveConfig is what the serve command's flags set.
type serveConfig struct {
	addr, db string
	site     *web.Site
	accounts accounts.Config
}

func parseServe(args []string, env lookupEnv) (serveConfig, error) {
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := flags.String("addr", "localhost:8080", "address to listen on")
	dbPath := flags.String("db", "", "SQLite database file; empty keeps data in memory")
	publicURL := flags.String("url", "", `address people reach the server at, such as "https://pm.example.com"; `+
		`https makes cookies HTTPS-only (default: http:// and -addr)`)
	registration := flags.String("registration", "closed", `who may create an account: "closed" (only admins add people) or "open" (anyone)`)
	passwords := flags.Bool("passwords", true, "allow signing in with a password")
	addressHeader := flags.String("client-ip-header", "", `header a reverse proxy puts the client's address in, such as "X-Forwarded-For"; `+
		`empty when clients connect directly`)
	if err := flagenv.Parse(flags, envPrefix, args, env); err != nil {
		return serveConfig{}, err
	}
	if flags.NArg() > 0 {
		return serveConfig{}, fmt.Errorf("serve: unexpected argument %q", flags.Arg(0))
	}
	u, err := siteURL(*publicURL, *addr)
	if err != nil {
		return serveConfig{}, err
	}
	reg, err := accounts.ParseRegistration(*registration)
	if err != nil {
		return serveConfig{}, err
	}
	return serveConfig{
		addr:     *addr,
		db:       *dbPath,
		site:     &web.Site{Name: "pm", URL: u, AddressHeader: *addressHeader},
		accounts: accounts.Config{Registration: reg, PasswordsOff: !*passwords},
	}, nil
}

// siteURL checks the -url flag, or makes one from the listening address.
func siteURL(raw, addr string) (*url.URL, error) {
	if raw == "" {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("-addr %q: %w", addr, err)
		}
		if host == "" {
			host = "localhost"
		}
		return &url.URL{Scheme: "http", Host: net.JoinHostPort(host, port)}, nil
	}
	u, err := url.Parse(raw)
	switch {
	case err != nil:
		return nil, fmt.Errorf("-url: %w", err)
	case u.Scheme != "http" && u.Scheme != "https", u.Host == "":
		return nil, fmt.Errorf(`-url %q must start with "https://" or "http://" and name a host`, raw)
	case u.Path != "" && u.Path != "/", u.RawQuery != "", u.Fragment != "", u.User != nil:
		return nil, fmt.Errorf("-url %q must be only a scheme and host: the server cannot be served under a path", raw)
	}
	return &url.URL{Scheme: u.Scheme, Host: u.Host}, nil
}

func serve(ctx context.Context, args []string, env lookupEnv) error {
	cfg, err := parseServe(args, env)
	if err != nil {
		return err
	}
	a, err := openApp(ctx, cfg.db, cfg.accounts)
	if err != nil {
		return err
	}
	defer a.close()
	if err := a.greet(ctx, cfg); err != nil {
		return err
	}

	var protocols http.Protocols
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true) // gRPC needs HTTP/2; this allows it without TLS.
	server := &http.Server{
		Addr:              cfg.addr,
		Handler:           newHandler(a, cfg.site),
		Protocols:         &protocols,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errc := make(chan error, 1)
	go func() {
		slog.Info("listening", "addr", cfg.addr, "url", cfg.site.URL.String(), "storage", storageName(cfg.db),
			"registration", cfg.accounts.Registration.String(), "passwords", !cfg.accounts.PasswordsOff, "version", version)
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
func (a *app) greet(ctx context.Context, cfg serveConfig) error {
	sys := auth.NewContext(ctx, auth.SystemCaller)
	if cfg.db == "" {
		admin, err := a.createDevAdmin(sys)
		if err != nil {
			return err
		}
		slog.Warn("data is in memory and lost on exit; created an admin to try it with",
			"email", devAdminEmail, "password", admin.password, "api_key", admin.apiKey,
			"sign_in", cfg.site.URL.JoinPath("sign-in").String())
		return nil
	}
	users, err := a.accounts.ListUsers(sys, &accountsv1.ListUsersRequest{PageSize: 1})
	if err != nil {
		return err
	}
	if len(users.GetUsers()) == 0 {
		setup, err := a.accounts.StartSetup(sys)
		if err != nil {
			return err
		}
		if setup != "" {
			link := cfg.site.URL.JoinPath("setup")
			link.RawQuery = url.Values{"token": {setup}}.Encode()
			slog.Warn("there are no users yet; open this link to create the first admin. It works once, until the server restarts",
				"link", link.String())
		}
		slog.Warn("there are no users yet; you can create the first admin with: " +
			`pm-server create-user -db ` + cfg.db + ` -email you@example.com -name "Your Name" -admin`)
	}
	n, err := a.sqlite.CountLegacyProjects(ctx)
	if err != nil {
		return err
	}
	if n > 0 {
		slog.Warn(fmt.Sprintf("found %s from before workspaces, out of reach; move them into a workspace with: "+
			"pm-server adopt-projects -db %s -workspace workspaces/...", projects(n), cfg.db))
	}
	return nil
}

const devAdminEmail = "admin@localhost"

// devAdmin is the throwaway admin of a server with data in memory.
type devAdmin struct {
	password, apiKey string
}

// createDevAdmin creates an admin with a random password and an API key.
func (a *app) createDevAdmin(sys context.Context) (devAdmin, error) {
	user, err := a.accounts.CreateUser(sys, &accountsv1.CreateUserRequest{
		User: &accountsv1.User{DisplayName: "Admin", Email: devAdminEmail, Admin: true},
	})
	if err != nil {
		return devAdmin{}, err
	}
	password := rand.Text()
	if err := a.accounts.SetPassword(sys, user.GetUser().GetName(), password); err != nil {
		return devAdmin{}, err
	}
	key, err := a.accounts.CreateApiKey(sys, &accountsv1.CreateApiKeyRequest{
		Parent: user.GetUser().GetName(), ApiKey: &accountsv1.ApiKey{DisplayName: "Development"},
	})
	if err != nil {
		return devAdmin{}, err
	}
	return devAdmin{password: password, apiKey: key.GetSecret()}, nil
}

// newHandler mounts every protocol, and the pages, on one handler. Each is
// an adapter over the same services; none of them contains business rules.
func newHandler(a *app, site *web.Site) http.Handler {
	// The pages: signing in, accounts, and the stylesheet.
	pagesMux := http.NewServeMux()
	pages.New(site, a.accounts).Register(pagesMux)
	pagesMux.Handle("GET /static/", web.Static())
	pagesMux.Handle("GET /{$}", http.RedirectHandler("/account", http.StatusSeeOther))

	// gRPC, gRPC-Web and Connect (HTTP/JSON), next to the pages. The auth
	// middleware passes each request's API key or session cookie on to the
	// services, which decide.
	opts := connect.WithInterceptors(connectx.ErrorInterceptor())
	inner := http.NewServeMux()
	for _, mount := range []func() (string, http.Handler){
		func() (string, http.Handler) { return accountsv1connect.NewUserServiceHandler(a.accounts, opts) },
		func() (string, http.Handler) { return accountsv1connect.NewWorkspaceServiceHandler(a.accounts, opts) },
		func() (string, http.Handler) { return accountsv1connect.NewApiKeyServiceHandler(a.accounts, opts) },
		func() (string, http.Handler) { return accountsv1connect.NewSessionServiceHandler(a.accounts, opts) },
		func() (string, http.Handler) { return pmv1connect.NewProjectServiceHandler(a.projects, opts) },
		func() (string, http.Handler) { return pmv1connect.NewIssueServiceHandler(a.issues, opts) },
	} {
		inner.Handle(mount())
	}
	inner.Handle("/", web.Headers(pagesMux))

	// MCP over streamable HTTP, which needs a valid API key to connect.
	// Agents are programs, so session cookies do not reach it.
	mcpServer := mcp.NewServer(&mcp.Implementation{Name: "pm", Version: version}, nil)
	accountsmcp.Register(mcpServer, a.accounts)
	mcptools.Register(mcpServer, a.projects, a.issues)
	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return mcpServer }, nil)

	mux := http.NewServeMux()
	mux.Handle("/", auth.Middleware(a.accounts, auth.SessionCookie(site.SessionCookie(), a.accounts))(inner))
	mux.Handle("/mcp", mcpx.RequireAuth(a.accounts, mcpHandler))

	// Session cookies authenticate the API as well as the pages, and
	// browsers send cookies with requests that other sites start. This
	// refuses those that would change something.
	crossOrigin := http.NewCrossOriginProtection()
	if err := crossOrigin.AddTrustedOrigin(site.URL.Scheme + "://" + site.URL.Host); err != nil {
		panic(err) // siteURL already checked it.
	}
	return crossOrigin.Handler(mux)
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

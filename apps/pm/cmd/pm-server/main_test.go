package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/reflect/protoreflect"

	accountsv1 "github.com/lstellway/foundations/gen/accounts/v1"
	"github.com/lstellway/foundations/gen/accounts/v1/accountsv1connect"
	pmv1 "github.com/lstellway/foundations/gen/pm/v1"
	"github.com/lstellway/foundations/gen/pm/v1/pmv1connect"
	"github.com/lstellway/foundations/platform/accounts"
	"github.com/lstellway/foundations/platform/apitest"
	"github.com/lstellway/foundations/platform/auth"
	"github.com/lstellway/foundations/platform/web"
)

// testServer is the whole server, with data in memory and an admin to act
// as.
type testServer struct {
	t             *testing.T
	app           *app
	srv           *httptest.Server
	site          *web.Site
	adminKey      string
	adminPassword string
	ws            string // The admin's personal workspace.
}

func newTestServer(t *testing.T) *testServer {
	t.Helper()
	a, err := openApp(t.Context(), "", accounts.Config{})
	if err != nil {
		t.Fatal(err)
	}
	admin, err := a.createDevAdmin(auth.NewContext(t.Context(), auth.SystemCaller))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(nil)
	site := &web.Site{Name: "pm", URL: &url.URL{Scheme: "https", Host: srv.Listener.Addr().String()}}
	srv.Config.Handler = newHandler(a, site)
	srv.EnableHTTP2 = true // gRPC requires HTTP/2.
	srv.StartTLS()
	t.Cleanup(srv.Close)

	s := &testServer{t: t, app: a, srv: srv, site: site, adminKey: admin.apiKey, adminPassword: admin.password}
	key := admin.apiKey
	workspaces, err := accountsv1connect.NewWorkspaceServiceClient(s.client(key), srv.URL).
		ListWorkspaces(t.Context(), &accountsv1.ListWorkspacesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	s.ws = workspaces.GetWorkspaces()[0].GetName()
	return s
}

// client returns an HTTP client that sends key with every request, or no
// credentials if key is empty.
func (s *testServer) client(key string) *http.Client {
	c := *s.srv.Client()
	if key != "" {
		c.Transport = bearer{key: key, next: c.Transport}
	}
	return &c
}

type bearer struct {
	key  string
	next http.RoundTripper
}

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.key)
	return b.next.RoundTrip(r)
}

func (s *testServer) mcp(key string) (*mcp.ClientSession, error) {
	return mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v0"}, nil).Connect(s.t.Context(),
		&mcp.StreamableClientTransport{Endpoint: s.srv.URL + "/mcp", HTTPClient: s.client(key)}, nil)
}

func (s *testServer) mustMCP(key string) *mcp.ClientSession {
	s.t.Helper()
	session, err := s.mcp(key)
	if err != nil {
		s.t.Fatalf("MCP connect: %v", err)
	}
	s.t.Cleanup(func() { session.Close() })
	return session
}

func callTool(t *testing.T, session *mcp.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s over MCP: %v", name, err)
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String(), res.IsError
}

// TestProtocolsShareOneService checks the wiring end to end: data created
// over one protocol is visible over the others, and errors keep their
// meaning across protocol boundaries.
func TestProtocolsShareOneService(t *testing.T) {
	s := newTestServer(t)
	ctx := t.Context()

	// Connect protocol: HTTP/JSON.
	jsonClient := pmv1connect.NewProjectServiceClient(s.client(s.adminKey), s.srv.URL, connect.WithProtoJSON())
	created, err := jsonClient.CreateProject(ctx, &pmv1.CreateProjectRequest{
		Parent: s.ws, Project: &pmv1.Project{DisplayName: "Pilot"},
	})
	if err != nil {
		t.Fatalf("CreateProject over Connect: %v", err)
	}
	name := created.GetProject().GetName()

	_, err = jsonClient.GetProject(ctx, &pmv1.GetProjectRequest{Name: s.ws + "/projects/missing"})
	if code := connect.CodeOf(err); code != connect.CodeNotFound {
		t.Errorf("GetProject(missing) code = %v, want not_found (err: %v)", code, err)
	}

	// gRPC protocol.
	grpcClient := pmv1connect.NewProjectServiceClient(s.client(s.adminKey), s.srv.URL, connect.WithGRPC())
	got, err := grpcClient.GetProject(ctx, &pmv1.GetProjectRequest{Name: name})
	if err != nil {
		t.Fatalf("GetProject over gRPC: %v", err)
	}
	if got.GetProject().GetDisplayName() != "Pilot" {
		t.Errorf("gRPC sees %v", got.GetProject())
	}
	_, err = grpcClient.CreateProject(ctx, &pmv1.CreateProjectRequest{Parent: s.ws})
	var ce *connect.Error
	if !errors.As(err, &ce) || ce.Code() != connect.CodeInvalidArgument || ce.Message() != "project is required" {
		t.Errorf("CreateProject(empty) over gRPC = %v, want invalid_argument", err)
	}

	// MCP over streamable HTTP.
	session := s.mustMCP(s.adminKey)
	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) != 16 { // 11 for pm, 5 for accounts.
		t.Errorf("got %d MCP tools, want 16", len(tools.Tools))
	}
	if out, isErr := callTool(t, session, "list_workspaces", map[string]any{}); isErr || !strings.Contains(out, s.ws) {
		t.Errorf("list_workspaces over MCP = %s, want it to include %s", out, s.ws)
	}
	if out, isErr := callTool(t, session, "list_projects", map[string]any{"parent": s.ws}); isErr || !strings.Contains(out, name) {
		t.Errorf("list_projects over MCP = %s, want it to include %s", out, name)
	}
	if out, isErr := callTool(t, session, "get_project", map[string]any{"name": s.ws + "/projects/missing"}); !isErr || !strings.HasPrefix(out, "not_found:") {
		t.Errorf("get_project(missing) over MCP = %s, want not_found tool error", out)
	}
}

// TestAuthOverEveryProtocol checks that every protocol passes credentials
// on and reports rejections in its own form.
func TestAuthOverEveryProtocol(t *testing.T) {
	s := newTestServer(t)
	ctx := t.Context()

	// The admin creates a project, and a second user with their own key.
	projects := pmv1connect.NewProjectServiceClient(s.client(s.adminKey), s.srv.URL)
	created, err := projects.CreateProject(ctx, &pmv1.CreateProjectRequest{Parent: s.ws, Project: &pmv1.Project{DisplayName: "Private"}})
	if err != nil {
		t.Fatal(err)
	}
	project := created.GetProject().GetName()
	bob, err := accountsv1connect.NewUserServiceClient(s.client(s.adminKey), s.srv.URL).CreateUser(ctx, &accountsv1.CreateUserRequest{
		User: &accountsv1.User{DisplayName: "Bob", Email: "bob@example.com"},
	})
	if err != nil {
		t.Fatalf("CreateUser over Connect: %v", err)
	}
	bobKey, err := s.app.accounts.CreateApiKey(auth.NewContext(ctx, auth.Caller{User: bob.GetUser().GetName()}),
		&accountsv1.CreateApiKeyRequest{Parent: "users/me", ApiKey: &accountsv1.ApiKey{DisplayName: "Bob's"}})
	if err != nil {
		t.Fatal(err)
	}

	for _, protocol := range []struct {
		name string
		opts []connect.ClientOption
	}{
		{"Connect", []connect.ClientOption{connect.WithProtoJSON()}},
		{"gRPC", []connect.ClientOption{connect.WithGRPC()}},
		{"gRPC-Web", []connect.ClientOption{connect.WithGRPCWeb()}},
	} {
		get := func(key string) error {
			client := pmv1connect.NewProjectServiceClient(s.client(key), s.srv.URL, protocol.opts...)
			_, err := client.GetProject(ctx, &pmv1.GetProjectRequest{Name: project})
			return err
		}
		if err := get(s.adminKey); err != nil {
			t.Errorf("%s with the owner's key: %v", protocol.name, err)
		}
		if code := connect.CodeOf(get("")); code != connect.CodeUnauthenticated {
			t.Errorf("%s without a key: code = %v, want unauthenticated", protocol.name, code)
		}
		err := get("fnd_wrong")
		if ce := new(connect.Error); !errors.As(err, &ce) || ce.Code() != connect.CodeUnauthenticated || ce.Message() != "invalid API key" {
			t.Errorf("%s with a wrong key: %v, want unauthenticated: invalid API key", protocol.name, err)
		}
		if code := connect.CodeOf(get(bobKey.GetSecret())); code != connect.CodePermissionDenied {
			t.Errorf("%s with a stranger's key: code = %v, want permission_denied", protocol.name, code)
		}
	}

	// users/me over Connect is the key's owner.
	me, err := accountsv1connect.NewUserServiceClient(s.client(bobKey.GetSecret()), s.srv.URL).
		GetUser(ctx, &accountsv1.GetUserRequest{Name: "users/me"})
	if err != nil || me.GetUser().GetEmail() != "bob@example.com" {
		t.Errorf("users/me with Bob's key = %v, %v", me.GetUser(), err)
	}

	// MCP refuses to connect without a valid key.
	for desc, key := range map[string]string{"no key": "", "wrong key": "fnd_wrong"} {
		if session, err := s.mcp(key); err == nil {
			session.Close()
			t.Errorf("MCP connected with %s", desc)
		}
	}
	// And acts as the key's owner once connected.
	session := s.mustMCP(bobKey.GetSecret())
	if out, isErr := callTool(t, session, "get_project", map[string]any{"name": project}); !isErr || !strings.HasPrefix(out, "permission_denied:") {
		t.Errorf("get_project with a stranger's key over MCP = %s, want permission_denied", out)
	}
	if out, isErr := callTool(t, session, "get_user", map[string]any{"name": "users/me"}); isErr || !strings.Contains(out, "bob@example.com") {
		t.Errorf("get_user(users/me) over MCP = %s, want Bob", out)
	}
}

// TestEveryMethodIsServed calls every RPC in the protos over plain HTTP
// with an empty request and no credentials. Each must reach its service,
// which refuses it: unauthenticated, or invalid_argument for methods that
// read the resource name before checking access. Methods marked
// NO_SIDE_EFFECTS must also be callable with GET, and only they.
func TestEveryMethodIsServed(t *testing.T) {
	s := newTestServer(t)
	client := s.client("")
	// call returns the HTTP status and the Connect error code, if any.
	call := func(t *testing.T, method, url string) (int, string) {
		t.Helper()
		var body io.Reader
		if method == http.MethodPost {
			body = strings.NewReader("{}")
		}
		req, err := http.NewRequestWithContext(t.Context(), method, url, body)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var e struct{ Code string }
		_ = json.NewDecoder(resp.Body).Decode(&e) // Not every refusal has a body.
		return resp.StatusCode, e.Code
	}
	refused := func(code string) bool { return code == "unauthenticated" || code == "invalid_argument" }
	for _, pkg := range []protoreflect.FullName{"accounts.v1", "pm.v1"} {
		for _, md := range apitest.Methods(t, pkg) {
			t.Run(string(md.FullName()), func(t *testing.T) {
				path := s.srv.URL + "/" + string(md.Parent().FullName()) + "/" + string(md.Name())
				if status, code := call(t, http.MethodPost, path); !refused(code) {
					t.Errorf("POST: status %d, code %q; want unauthenticated or invalid_argument", status, code)
				}
				status, code := call(t, http.MethodGet, path+"?connect=v1&encoding=json&message=%7B%7D")
				switch {
				case apitest.ReadOnly(md) && !refused(code):
					t.Errorf("GET: status %d, code %q; want unauthenticated or invalid_argument", status, code)
				case !apitest.ReadOnly(md) && status != http.StatusMethodNotAllowed:
					t.Errorf("GET: status %d, want %d", status, http.StatusMethodNotAllowed)
				}
			})
		}
	}
}

// TestToolsAreDescribed checks that every MCP tool has the hints of the RPC
// it wraps, and that proto comments reach every field of its schemas.
func TestToolsAreDescribed(t *testing.T) {
	s := newTestServer(t)
	res, err := s.mustMCP(s.adminKey).ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range res.Tools {
		// AddMethod sets one or the other only when it finds the RPC.
		if a := tool.Annotations; a == nil || (!a.ReadOnlyHint && a.DestructiveHint == nil) {
			t.Errorf("%s: hints not set from an RPC: %+v", tool.Name, a)
		}
		checkDescribed(t, tool.Name+" input", tool.InputSchema)
		checkDescribed(t, tool.Name+" output", tool.OutputSchema)
	}
}

// checkDescribed reports every property in a JSON Schema, at any depth,
// that has no description.
func checkDescribed(t *testing.T, path string, schema any) {
	t.Helper()
	s, ok := schema.(map[string]any)
	if !ok {
		return
	}
	props, _ := s["properties"].(map[string]any)
	for name, p := range props {
		if d, _ := p.(map[string]any)["description"].(string); d == "" {
			t.Errorf("%s.%s has no description", path, name)
		}
		checkDescribed(t, path+"."+name, p)
	}
	checkDescribed(t, path+"[]", s["items"])
	checkDescribed(t, path+"{}", s["additionalProperties"])
}

// TestIssuesOverEveryProtocol creates, moves and lists issues across
// protocols, including enum and list fields in JSON.
func TestIssuesOverEveryProtocol(t *testing.T) {
	s := newTestServer(t)
	ctx := t.Context()

	projects := pmv1connect.NewProjectServiceClient(s.client(s.adminKey), s.srv.URL, connect.WithProtoJSON())
	p, err := projects.CreateProject(ctx, &pmv1.CreateProjectRequest{Parent: s.ws, Project: &pmv1.Project{DisplayName: "P"}})
	if err != nil {
		t.Fatal(err)
	}
	parent := p.GetProject().GetName()

	// Connect (HTTP/JSON) creates the first issue.
	jsonIssues := pmv1connect.NewIssueServiceClient(s.client(s.adminKey), s.srv.URL, connect.WithProtoJSON())
	first, err := jsonIssues.CreateIssue(ctx, &pmv1.CreateIssueRequest{Parent: parent, Issue: &pmv1.Issue{Title: "First"}})
	if err != nil {
		t.Fatalf("CreateIssue over Connect: %v", err)
	}

	// MCP creates the second, using enum names and a list.
	session := s.mustMCP(s.adminKey)
	if out, isErr := callTool(t, session, "create_issue", map[string]any{
		"parent": parent,
		"issue":  map[string]any{"title": "Second", "status": "STATUS_TODO", "labels": []string{"bug"}, "dueDate": "2026-06-30"},
	}); isErr {
		t.Fatalf("create_issue over MCP: %s", out)
	}
	second := parent + "/issues/2"

	// gRPC moves the second issue to the top and reads it back.
	grpcIssues := pmv1connect.NewIssueServiceClient(s.client(s.adminKey), s.srv.URL, connect.WithGRPC())
	if _, err := grpcIssues.MoveIssue(ctx, &pmv1.MoveIssueRequest{
		Name: second, Position: &pmv1.MoveIssueRequest_Before{Before: first.GetIssue().GetName()},
	}); err != nil {
		t.Fatalf("MoveIssue over gRPC: %v", err)
	}
	listed, err := grpcIssues.ListIssues(ctx, &pmv1.ListIssuesRequest{Parent: parent})
	if err != nil {
		t.Fatalf("ListIssues over gRPC: %v", err)
	}
	var titles []string
	for _, i := range listed.GetIssues() {
		titles = append(titles, i.GetTitle())
	}
	if strings.Join(titles, ",") != "Second,First" {
		t.Errorf("order over gRPC = %v, want [Second First]", titles)
	}
	got := listed.GetIssues()[0]
	if got.GetStatus() != pmv1.Issue_STATUS_TODO || got.GetDueDate() != "2026-06-30" || len(got.GetLabels()) != 1 {
		t.Errorf("issue created over MCP = %v", got)
	}
	if got.GetCreator() == "" || got.GetCreator() != first.GetIssue().GetCreator() {
		t.Errorf("creators = %q over MCP, %q over Connect; want the admin for both", got.GetCreator(), first.GetIssue().GetCreator())
	}

	// Filters and order work over every protocol, and deleting a project
	// with issues needs force.
	if out, isErr := callTool(t, session, "list_issues", map[string]any{
		"parent": parent, "filter": "status = STATUS_BACKLOG", "orderBy": "title",
	}); isErr || !strings.Contains(out, "First") || strings.Contains(out, "Second") {
		t.Errorf("list_issues(backlog) over MCP = %s", out)
	}
	if out, isErr := callTool(t, session, "list_issues", map[string]any{
		"parent": parent, "filter": "status = DONE",
	}); !isErr || !strings.HasPrefix(out, "invalid_argument:") || !strings.Contains(out, "STATUS_DONE") {
		t.Errorf("list_issues(bad filter) over MCP = %s, want invalid_argument naming the values", out)
	}
	byTitle, err := jsonIssues.ListIssues(ctx, &pmv1.ListIssuesRequest{
		Parent: parent, Filter: `creator = "users/me"`, OrderBy: "title desc", PageSize: 1,
	})
	if err != nil || len(byTitle.GetIssues()) != 1 || byTitle.GetIssues()[0].GetTitle() != "Second" || byTitle.GetNextPageToken() == "" {
		t.Fatalf("ListIssues(filter, order) over Connect JSON = %v, %v", byTitle, err)
	}
	next, err := grpcIssues.ListIssues(ctx, &pmv1.ListIssuesRequest{
		Parent: parent, Filter: `creator = "users/me"`, OrderBy: "title desc", PageSize: 1, PageToken: byTitle.GetNextPageToken(),
	})
	if err != nil || len(next.GetIssues()) != 1 || next.GetIssues()[0].GetTitle() != "First" {
		t.Errorf("second page over gRPC = %v, %v; want First", next, err)
	}
	if out, isErr := callTool(t, session, "delete_project", map[string]any{"name": parent}); !isErr || !strings.HasPrefix(out, "failed_precondition:") {
		t.Errorf("delete_project over MCP = %s, want failed_precondition tool error", out)
	}
	if _, err := projects.DeleteProject(ctx, &pmv1.DeleteProjectRequest{Name: parent, Force: true}); err != nil {
		t.Fatalf("DeleteProject(force) over Connect: %v", err)
	}
	_, err = jsonIssues.GetIssue(ctx, &pmv1.GetIssueRequest{Name: second})
	if code := connect.CodeOf(err); code != connect.CodeNotFound {
		t.Errorf("GetIssue after project delete: code = %v, want not_found", code)
	}
}

// TestCommands sets up a database the way an administrator would.
func TestCommands(t *testing.T) {
	ctx := t.Context()
	db := filepath.Join(t.TempDir(), "pm.db")
	runOK := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if err := run(ctx, args, &out, noEnv); err != nil {
			t.Fatalf("pm-server %s: %v", strings.Join(args, " "), err)
		}
		return out.String()
	}

	out := runOK("create-user", "-db", db, "-email", "Admin@Example.com", "-name", "Admin", "-admin")
	if !strings.Contains(out, "admin@example.com") || !strings.Contains(out, "workspaces/") {
		t.Errorf("create-user printed %q", out)
	}
	secret := strings.TrimSpace(runOK("create-key", "-db", db, "-email", "admin@example.com", "-name", "Laptop", "-read-only"))

	a, err := openApp(ctx, db, accounts.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer a.close()
	caller, err := a.accounts.Authenticate(ctx, secret)
	if err != nil || !caller.ReadOnly {
		t.Fatalf("authenticating the printed key = %+v, %v; want a read-only caller", caller, err)
	}
	workspaces, err := a.accounts.ListWorkspaces(auth.NewContext(ctx, caller), &accountsv1.ListWorkspacesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if out := runOK("adopt-projects", "-db", db, "-workspace", workspaces.GetWorkspaces()[0].GetName()); !strings.Contains(out, "Moved 0 projects") {
		t.Errorf("adopt-projects printed %q", out)
	}

	out = runOK("password-link", "-db", db, "-email", "Admin@Example.com", "-url", "https://pm.example.com")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	token, ok := strings.CutPrefix(lines[len(lines)-1], "https://pm.example.com/set-password?token=")
	if !ok {
		t.Fatalf("password-link printed %q", out)
	}
	if _, err := a.accounts.CheckPasswordLink(ctx, token); err != nil {
		t.Errorf("the printed link does not work: %v", err)
	}

	runOK("create-user", "-db", db, "-email", "dee@example.com", "-name", "Dee")
	sys := auth.NewContext(ctx, auth.SystemCaller)
	dee, err := a.userByEmail(sys, "dee@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.accounts.DisableUser(sys, &accountsv1.DisableUserRequest{Name: dee.GetName()}); err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{
		{"password-link", "-db", db, "-email", "nobody@example.com"},                    // No such user.
		{"password-link", "-db", db, "-email", "dee@example.com"},                       // Disabled.
		{"password-link", "-db", db, "-email", "admin@example.com", "-passwords=false"}, // Passwords off.
		{"password-link", "-db", db, "-email", "admin@example.com", "-url", "ftp://x"},  // Bad -url.
		{"create-user", "-db", db, "-email", "admin@example.com", "-name", "Again"},     // Email taken.
		{"create-key", "-db", db, "-email", "nobody@example.com", "-name", "X"},         // No such user.
		{"create-key", "-db", db, "-email", "admin@example.com"},                        // No -name.
		{"adopt-projects", "-db", db, "-workspace", "workspaces/missing"},
		{"bogus"},
	} {
		if err := run(context.Background(), args, new(bytes.Buffer), noEnv); err == nil {
			t.Errorf("pm-server %s succeeded", strings.Join(args, " "))
		}
	}
}

func noEnv(string) (string, bool) { return "", false }

func envOf(m map[string]string) lookupEnv {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

// TestBrowserSignIn signs in on the pages and uses the session cookie with
// the API, as pages that call the API would.
func TestBrowserSignIn(t *testing.T) {
	s := newTestServer(t)
	ctx := t.Context()
	jar, _ := cookiejar.New(nil)
	browser := *s.srv.Client()
	browser.Jar = jar
	browser.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	resp, err := browser.PostForm(s.srv.URL+"/sign-in", url.Values{
		"email": {devAdminEmail}, "password": {s.adminPassword}, "next": {"/account"},
	})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/account" {
		t.Fatalf("sign in: status %d to %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	cookies := jar.Cookies(&url.URL{Scheme: "https", Host: s.site.URL.Host})
	if len(cookies) != 1 || cookies[0].Name != "__Host-session" {
		t.Fatalf("cookies = %v, want __Host-session over HTTPS", cookies)
	}

	// The cookie works with the API, from the server's own pages.
	me, err := accountsv1connect.NewUserServiceClient(&browser, s.srv.URL).GetUser(ctx, &accountsv1.GetUserRequest{Name: "users/me"})
	if err != nil || me.GetUser().GetEmail() != devAdminEmail {
		t.Errorf("users/me with the session cookie = %v, %v", me.GetUser(), err)
	}
	sessions, err := accountsv1connect.NewSessionServiceClient(&browser, s.srv.URL).ListSessions(ctx, &accountsv1.ListSessionsRequest{Parent: "users/me"})
	if err != nil || len(sessions.GetSessions()) != 1 {
		t.Errorf("ListSessions with the session cookie = %v, %v; want this session", sessions.GetSessions(), err)
	}

	// A page on another site cannot use it to change anything.
	req, _ := http.NewRequestWithContext(ctx, "POST", s.srv.URL+"/accounts.v1.WorkspaceService/CreateWorkspace",
		strings.NewReader(`{"workspace": {"displayName": "Planted"}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.example")
	resp, err = browser.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("cross-origin API call with the cookie: status %d, want 403", resp.StatusCode)
	}

	// MCP takes API keys only.
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v0"}, nil).Connect(ctx,
		&mcp.StreamableClientTransport{Endpoint: s.srv.URL + "/mcp", HTTPClient: &browser}, nil)
	if err == nil {
		session.Close()
		t.Error("MCP connected with only a session cookie")
	}

	// "/" leads to the account page for now.
	resp, err = browser.Get(s.srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.Header.Get("Location") != "/account" {
		t.Errorf("/ redirects to %q, want /account", resp.Header.Get("Location"))
	}
}

func TestParseServe(t *testing.T) {
	cfg, err := parseServe(nil, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.addr != "localhost:8080" || cfg.site.URL.String() != "http://localhost:8080" || cfg.site.Secure() ||
		cfg.accounts != (accounts.Config{}) || cfg.db != "" {
		t.Errorf("defaults = %+v, site %+v", cfg, cfg.site)
	}

	cfg, err = parseServe([]string{"-registration", "open"}, envOf(map[string]string{
		"PM_ADDR": ":9000", "PM_URL": "https://pm.example.com/", "PM_PASSWORDS": "false",
		"PM_REGISTRATION": "closed", "PM_CLIENT_IP_HEADER": "X-Forwarded-For", "PM_DB": "pm.db",
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := accounts.Config{Registration: accounts.RegistrationOpen, PasswordsOff: true}
	if cfg.addr != ":9000" || cfg.site.URL.String() != "https://pm.example.com" || cfg.site.SessionCookie() != "__Host-session" ||
		cfg.accounts != want || cfg.site.AddressHeader != "X-Forwarded-For" || cfg.db != "pm.db" {
		t.Errorf("from env and flags = %+v, site %+v", cfg, cfg.site)
	}
	if cfg, _ := parseServe([]string{"-addr", ":9000"}, noEnv); cfg.site.URL.String() != "http://localhost:9000" {
		t.Errorf("url from -addr :9000 = %v", cfg.site.URL)
	}

	for _, args := range [][]string{
		{"-url", "pm.example.com"},
		{"-url", "ftp://pm.example.com"},
		{"-url", "https://pm.example.com/pm"},
		{"-url", "https://pm.example.com?x=1"},
		{"-registration", "invite"},
		{"-addr", "nonsense"},
		{"stray"},
	} {
		if _, err := parseServe(args, noEnv); err == nil {
			t.Errorf("parseServe(%q) succeeded", args)
		}
	}
	if _, err := parseServe(nil, envOf(map[string]string{"PM_PASSWORDS": "maybe"})); err == nil || !strings.Contains(err.Error(), "PM_PASSWORDS") {
		t.Errorf("bad PM_PASSWORDS: %v, want an error naming it", err)
	}
}

// TestCommandsReadEnv checks that commands take flags from the environment.
func TestCommandsReadEnv(t *testing.T) {
	db := filepath.Join(t.TempDir(), "pm.db")
	var out bytes.Buffer
	err := run(t.Context(), []string{"create-user", "-email", "a@example.com", "-name", "A"}, &out, envOf(map[string]string{"PM_DB": db}))
	if err != nil || !strings.Contains(out.String(), "a@example.com") {
		t.Errorf("create-user with PM_DB: %v, printed %q", err, out.String())
	}
}

// TestSetupLink starts a server on an empty database the way an
// administrator would, and follows the setup link it logs.
func TestSetupLink(t *testing.T) {
	cfg, err := parseServe([]string{"-db", filepath.Join(t.TempDir(), "pm.db"), "-url", "https://pm.example.com"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	a, err := openApp(t.Context(), cfg.db, cfg.accounts)
	if err != nil {
		t.Fatal(err)
	}
	defer a.close()
	var logs bytes.Buffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	if err := a.greet(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	_, after, ok := strings.Cut(logs.String(), `link="https://pm.example.com/setup?token=`)
	if !ok {
		t.Fatalf("no setup link in the log:\n%s", logs.String())
	}
	token, _, _ := strings.Cut(after, `"`)
	if err := a.accounts.CheckSetup(t.Context(), token); err != nil {
		t.Errorf("the logged link does not work: %v", err)
	}
}

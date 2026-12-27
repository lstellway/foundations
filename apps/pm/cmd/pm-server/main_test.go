package main

import (
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lstellway/foundations/apps/pm/internal/service"
	"github.com/lstellway/foundations/apps/pm/internal/storage/memory"
	pmv1 "github.com/lstellway/foundations/gen/pm/v1"
	"github.com/lstellway/foundations/gen/pm/v1/pmv1connect"
)

// TestProtocolsShareOneService checks the wiring end to end: data created
// over one protocol is visible over the others, and errors keep their
// meaning across protocol boundaries.
func TestProtocolsShareOneService(t *testing.T) {
	store := memory.New()
	srv := httptest.NewUnstartedServer(newHandler(service.NewProjects(store), service.NewIssues(store)))
	srv.EnableHTTP2 = true // gRPC requires HTTP/2.
	srv.StartTLS()
	t.Cleanup(srv.Close)
	ctx := t.Context()

	// Connect protocol: HTTP/JSON.
	jsonClient := pmv1connect.NewProjectServiceClient(srv.Client(), srv.URL, connect.WithProtoJSON())
	created, err := jsonClient.CreateProject(ctx, &pmv1.CreateProjectRequest{
		Project: &pmv1.Project{DisplayName: "Pilot"},
	})
	if err != nil {
		t.Fatalf("CreateProject over Connect: %v", err)
	}
	name := created.GetProject().GetName()

	_, err = jsonClient.GetProject(ctx, &pmv1.GetProjectRequest{Name: "projects/missing"})
	if code := connect.CodeOf(err); code != connect.CodeNotFound {
		t.Errorf("GetProject(missing) code = %v, want not_found (err: %v)", code, err)
	}

	// gRPC protocol.
	grpcClient := pmv1connect.NewProjectServiceClient(srv.Client(), srv.URL, connect.WithGRPC())
	got, err := grpcClient.GetProject(ctx, &pmv1.GetProjectRequest{Name: name})
	if err != nil {
		t.Fatalf("GetProject over gRPC: %v", err)
	}
	if got.GetProject().GetDisplayName() != "Pilot" {
		t.Errorf("gRPC sees %v", got.GetProject())
	}
	_, err = grpcClient.CreateProject(ctx, &pmv1.CreateProjectRequest{})
	var ce *connect.Error
	if !errors.As(err, &ce) || ce.Code() != connect.CodeInvalidArgument || ce.Message() != "project is required" {
		t.Errorf("CreateProject(empty) over gRPC = %v, want invalid_argument", err)
	}

	// MCP over streamable HTTP.
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v0"}, nil).Connect(ctx,
		&mcp.StreamableClientTransport{Endpoint: srv.URL + "/mcp", HTTPClient: srv.Client()}, nil)
	if err != nil {
		t.Fatalf("MCP connect: %v", err)
	}
	t.Cleanup(func() { session.Close() })

	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) != 11 {
		t.Errorf("got %d MCP tools, want 11", len(tools.Tools))
	}

	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "list_projects", Arguments: map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	if out := text(res); res.IsError || !strings.Contains(out, name) {
		t.Errorf("list_projects over MCP = %s, want it to include %s", out, name)
	}

	res, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "get_project", Arguments: map[string]any{"name": "projects/missing"}})
	if err != nil {
		t.Fatal(err)
	}
	if out := text(res); !res.IsError || !strings.HasPrefix(out, "not_found:") {
		t.Errorf("get_project(missing) over MCP = %s, want not_found tool error", out)
	}
}

// TestIssuesOverEveryProtocol creates, moves and lists issues across
// protocols, including enum and list fields in JSON.
func TestIssuesOverEveryProtocol(t *testing.T) {
	store := memory.New()
	srv := httptest.NewUnstartedServer(newHandler(service.NewProjects(store), service.NewIssues(store)))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	ctx := t.Context()

	projects := pmv1connect.NewProjectServiceClient(srv.Client(), srv.URL, connect.WithProtoJSON())
	p, err := projects.CreateProject(ctx, &pmv1.CreateProjectRequest{Project: &pmv1.Project{DisplayName: "P"}})
	if err != nil {
		t.Fatal(err)
	}
	parent := p.GetProject().GetName()

	// Connect (HTTP/JSON) creates the first issue.
	jsonIssues := pmv1connect.NewIssueServiceClient(srv.Client(), srv.URL, connect.WithProtoJSON())
	first, err := jsonIssues.CreateIssue(ctx, &pmv1.CreateIssueRequest{Parent: parent, Issue: &pmv1.Issue{Title: "First"}})
	if err != nil {
		t.Fatalf("CreateIssue over Connect: %v", err)
	}

	// MCP creates the second, using enum names and a list.
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v0"}, nil).Connect(ctx,
		&mcp.StreamableClientTransport{Endpoint: srv.URL + "/mcp", HTTPClient: srv.Client()}, nil)
	if err != nil {
		t.Fatalf("MCP connect: %v", err)
	}
	t.Cleanup(func() { session.Close() })
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "create_issue", Arguments: map[string]any{
		"parent": parent,
		"issue":  map[string]any{"title": "Second", "status": "STATUS_TODO", "labels": []string{"bug"}, "dueDate": "2026-06-30"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("create_issue over MCP: %s", text(res))
	}
	second := parent + "/issues/2"

	// gRPC moves the second issue to the top and reads it back.
	grpcIssues := pmv1connect.NewIssueServiceClient(srv.Client(), srv.URL, connect.WithGRPC())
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
	if got := listed.GetIssues()[0]; got.GetStatus() != pmv1.Issue_STATUS_TODO || got.GetDueDate() != "2026-06-30" || len(got.GetLabels()) != 1 {
		t.Errorf("issue created over MCP = %v", got)
	}

	// Filters work over MCP, and deleting a project with issues needs force.
	res, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "list_issues", Arguments: map[string]any{
		"parent": parent, "statuses": []string{"STATUS_BACKLOG"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if out := text(res); res.IsError || !strings.Contains(out, "First") || strings.Contains(out, "Second") {
		t.Errorf("list_issues(backlog) over MCP = %s", out)
	}
	res, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "delete_project", Arguments: map[string]any{"name": parent}})
	if err != nil {
		t.Fatal(err)
	}
	if out := text(res); !res.IsError || !strings.HasPrefix(out, "failed_precondition:") {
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

func text(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

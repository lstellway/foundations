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

// TestProtocolsShareOneService checks the wiring end to end: a project
// created over one protocol is visible over the others, and errors keep
// their meaning across protocol boundaries.
func TestProtocolsShareOneService(t *testing.T) {
	srv := httptest.NewUnstartedServer(newHandler(service.NewProjects(memory.New())))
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
	if len(tools.Tools) != 5 {
		t.Errorf("got %d MCP tools, want 5", len(tools.Tools))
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

func text(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

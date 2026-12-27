package mcpx

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/types/known/apipb"

	"github.com/lstellway/foundations/platform/errs"
)

// The tests use google.protobuf.Method and Api as stand-ins for API messages:
// they have strings, bools, enums and nested repeated messages.

func connect(t *testing.T, register func(*mcp.Server)) *mcp.ClientSession {
	t.Helper()
	ctx := t.Context()
	server := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "v0"}, nil)
	register(server)

	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	if _, err := server.Connect(ctx, serverTransport, nil); err != nil {
		t.Fatal(err)
	}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "client", Version: "v0"}, nil).Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}

func echo(_ context.Context, m *apipb.Method) (*apipb.Api, error) {
	if m.GetName() == "missing" {
		return nil, errs.New(errs.NotFound, "method %q not found", m.GetName())
	}
	return &apipb.Api{Name: "echo", Methods: []*apipb.Method{m}}, nil
}

func TestAddMethod(t *testing.T) {
	session := connect(t, func(s *mcp.Server) {
		AddMethod(s, mcp.Tool{Name: "echo", Description: "Echo a method."}, echo)
	})

	res, err := session.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "echo",
		Arguments: map[string]any{"name": "Get", "requestStreaming": true, "syntax": "SYNTAX_EDITIONS"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("unexpected tool error: %v", text(res))
	}

	var got struct {
		Name    string
		Methods []struct {
			Name             string
			RequestStreaming bool
			Syntax           string
		}
	}
	if err := json.Unmarshal([]byte(text(res)), &got); err != nil {
		t.Fatal(err)
	}
	if got.Name != "echo" || len(got.Methods) != 1 || got.Methods[0].Name != "Get" ||
		!got.Methods[0].RequestStreaming || got.Methods[0].Syntax != "SYNTAX_EDITIONS" {
		t.Errorf("unexpected result: %s", text(res))
	}
	if res.StructuredContent == nil {
		t.Error("structured content missing")
	}
}

func TestAddMethodErrors(t *testing.T) {
	session := connect(t, func(s *mcp.Server) {
		AddMethod(s, mcp.Tool{Name: "echo"}, echo)
	})

	tests := []struct {
		name string
		args map[string]any
		want string
	}{
		{"api error", map[string]any{"name": "missing"}, `not_found: method "missing" not found`},
		{"unknown field", map[string]any{"nope": 1}, "invalid_argument: invalid arguments"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "echo", Arguments: tt.args})
			if err != nil {
				t.Fatal(err)
			}
			if !res.IsError || !strings.HasPrefix(text(res), tt.want) {
				t.Errorf("got IsError=%v %q, want prefix %q", res.IsError, text(res), tt.want)
			}
		})
	}
}

func TestMessageSchema(t *testing.T) {
	s := MessageSchema((&apipb.Method{}).ProtoReflect().Descriptor())
	props := s["properties"].(Schema)

	if s["type"] != "object" {
		t.Errorf("root type = %v", s["type"])
	}
	if props["requestStreaming"].(Schema)["type"] != "boolean" {
		t.Errorf("requestStreaming = %v", props["requestStreaming"])
	}
	if enum := props["syntax"].(Schema)["enum"].([]string); len(enum) == 0 {
		t.Error("syntax enum values missing")
	}
	options := props["options"].(Schema)
	if options["type"] != "array" || options["items"].(Schema)["type"] != "object" {
		t.Errorf("options = %v", options)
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

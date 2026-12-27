// Package mcpx adapts the API layer to the Model Context Protocol by exposing
// API methods as MCP tools.
//
// Tool inputs and outputs use the same JSON form as the HTTP/JSON API
// (protojson), and input schemas are derived from the request message, so a
// tool never drifts from the method it wraps.
package mcpx

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/lstellway/foundations/platform/errs"
)

// Method is a unary API method.
type Method[Req, Resp proto.Message] func(context.Context, Req) (Resp, error)

// AddMethod registers method as an MCP tool. The caller supplies the tool's
// name, description and annotations; AddMethod fills in the input and output
// schemas and handles decoding, encoding and errors.
func AddMethod[Req, Resp proto.Message](s *mcp.Server, tool mcp.Tool, method Method[Req, Resp]) {
	var req Req
	var resp Resp
	tool.InputSchema = MessageSchema(req.ProtoReflect().Descriptor())
	tool.OutputSchema = MessageSchema(resp.ProtoReflect().Descriptor())

	s.AddTool(&tool, func(ctx context.Context, call *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx = callerContext(ctx, call)
		in := req.ProtoReflect().New().Interface().(Req)
		if args := call.Params.Arguments; len(args) > 0 {
			if err := protojson.Unmarshal(args, in); err != nil {
				return errorResult(ctx, tool.Name, errs.New(errs.InvalidArgument, "invalid arguments: %v", err)), nil
			}
		}

		out, err := method(ctx, in)
		if err != nil {
			return errorResult(ctx, tool.Name, err), nil
		}

		data, err := protojson.Marshal(out)
		if err != nil {
			return errorResult(ctx, tool.Name, fmt.Errorf("encode response: %w", err)), nil
		}
		return &mcp.CallToolResult{
			Content:           []mcp.Content{&mcp.TextContent{Text: string(data)}},
			StructuredContent: json.RawMessage(data),
		}, nil
	})
}

// errorResult reports a failed call as a tool error, which the model can see
// and react to, rather than a protocol error.
func errorResult(ctx context.Context, tool string, err error) *mcp.CallToolResult {
	code, msg := errs.Public(err)
	if code == errs.Internal {
		slog.ErrorContext(ctx, "internal error", "tool", tool, "error", err)
	}
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf("%s: %s", code, msg)}},
	}
}

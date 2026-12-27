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
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/lstellway/foundations/platform/errs"
)

// Method is a unary API method.
type Method[Req, Resp proto.Message] func(context.Context, Req) (Resp, error)

// AddMethod registers method as an MCP tool. The caller supplies the tool's
// name, description and title; AddMethod fills in the input and output
// schemas and handles decoding, encoding and errors.
//
// When Req and Resp are the request and response of an RPC, AddMethod also
// sets the tool's hints from it, replacing any the caller set: read-only for
// NO_SIDE_EFFECTS methods, idempotent for IDEMPOTENT ones, and destructive
// for every other method except Create methods, which only add.
func AddMethod[Req, Resp proto.Message](s *mcp.Server, tool mcp.Tool, method Method[Req, Resp]) {
	var req Req
	var resp Resp
	reqDesc, respDesc := req.ProtoReflect().Descriptor(), resp.ProtoReflect().Descriptor()
	tool.InputSchema = MessageSchema(reqDesc)
	tool.OutputSchema = MessageSchema(respDesc)
	if md := findMethod(reqDesc, respDesc); md != nil {
		tool.Annotations = hints(tool.Annotations, md)
	}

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

// findMethod returns the RPC in req's package that takes req and returns
// resp, or nil if there is none.
func findMethod(req, resp protoreflect.MessageDescriptor) protoreflect.MethodDescriptor {
	var found protoreflect.MethodDescriptor
	protoregistry.GlobalFiles.RangeFilesByPackage(req.ParentFile().Package(), func(f protoreflect.FileDescriptor) bool {
		services := f.Services()
		for i := range services.Len() {
			methods := services.Get(i).Methods()
			for j := range methods.Len() {
				md := methods.Get(j)
				if md.Input().FullName() == req.FullName() && md.Output().FullName() == resp.FullName() {
					found = md
					return false
				}
			}
		}
		return true
	})
	return found
}

// hints returns a copy of a with its hints set from md.
func hints(a *mcp.ToolAnnotations, md protoreflect.MethodDescriptor) *mcp.ToolAnnotations {
	out := mcp.ToolAnnotations{}
	if a != nil {
		out = *a
	}
	level := md.Options().(*descriptorpb.MethodOptions).GetIdempotencyLevel()
	out.ReadOnlyHint = level == descriptorpb.MethodOptions_NO_SIDE_EFFECTS
	out.IdempotentHint = level == descriptorpb.MethodOptions_IDEMPOTENT
	out.DestructiveHint = nil
	if !out.ReadOnlyHint {
		destructive := !strings.HasPrefix(string(md.Name()), "Create")
		out.DestructiveHint = &destructive
	}
	return &out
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

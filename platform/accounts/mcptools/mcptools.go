// Package mcptools exposes the parts of the accounts API that agents need as
// MCP tools: who they act for, and which workspaces they can use.
//
// Managing users, members and API keys, and deleting workspaces, are left
// out on purpose: they change who can reach what, and are for people to do
// over the API.
package mcptools

import (
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lstellway/foundations/platform/accounts"
	"github.com/lstellway/foundations/platform/mcpx"
)

// Register adds the accounts tools to s.
func Register(s *mcp.Server, a *accounts.Service) {
	mcpx.AddMethod(s, mcp.Tool{
		Name: "get_user",
		Description: `Get a user by resource name, e.g. {"name": "users/0193..."}. ` +
			`{"name": "users/me"} returns the user you are acting for. For other users you see only name and displayName.`,
		Annotations: &mcp.ToolAnnotations{Title: "Get user", ReadOnlyHint: true},
	}, a.GetUser)

	mcpx.AddMethod(s, mcp.Tool{
		Name: "list_workspaces",
		Description: `List the workspaces you are a member of. Data such as projects lives in a workspace: ` +
			`use a workspace's name (e.g. "workspaces/0193...") as the parent when listing or creating it. ` +
			`Returns up to pageSize workspaces (default 50) and a nextPageToken; pass it as pageToken, with the same filter and orderBy, to get the next page. ` +
			accounts.WorkspaceListHelp(),
		Annotations: &mcp.ToolAnnotations{Title: "List workspaces", ReadOnlyHint: true},
	}, a.ListWorkspaces)

	mcpx.AddMethod(s, mcp.Tool{
		Name:        "get_workspace",
		Description: `Get a workspace you are a member of, e.g. {"name": "workspaces/0193..."}.`,
		Annotations: &mcp.ToolAnnotations{Title: "Get workspace", ReadOnlyHint: true},
	}, a.GetWorkspace)

	mcpx.AddMethod(s, mcp.Tool{
		Name: "create_workspace",
		Description: `Create a workspace, e.g. {"workspace": {"displayName": "Home renovation"}}. displayName is required. ` +
			`You become its owner. Returns the new workspace, including its server-assigned name.`,
		Annotations: &mcp.ToolAnnotations{Title: "Create workspace"},
	}, a.CreateWorkspace)

	mcpx.AddMethod(s, mcp.Tool{
		Name: "list_members",
		Description: `List a workspace's members, e.g. {"parent": "workspaces/0193..."}. Each has a user ("users/...") and a role: ` +
			`ROLE_VIEWER can read the workspace's data, ROLE_EDITOR can also change it, ROLE_OWNER can also manage the workspace and its members. ` +
			`Returns up to pageSize members (default 50) and a nextPageToken; pass it as pageToken, with the same filter and orderBy, to get the next page. ` +
			`In filters, "users/me" stands for you: {"filter": "user = \"users/me\""} finds your own membership. ` +
			accounts.MemberListHelp(),
		Annotations: &mcp.ToolAnnotations{Title: "List members", ReadOnlyHint: true},
	}, a.ListMembers)
}

// Package mcptools exposes the pm API to AI agents as MCP tools.
//
// It chooses which API methods become tools and how each is described to a
// model; platform/mcpx does the protocol work. Tool arguments are the
// method's request message in JSON form.
package mcptools

import (
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lstellway/foundations/apps/pm/internal/service"
	"github.com/lstellway/foundations/platform/mcpx"
)

// Register adds the pm tools to s.
func Register(s *mcp.Server, projects *service.Projects) {
	destructive := true

	mcpx.AddMethod(s, mcp.Tool{
		Name:        "list_projects",
		Description: `List projects, oldest first. Returns up to pageSize projects (default 50) and a nextPageToken; pass it as pageToken to get the next page.`,
		Annotations: &mcp.ToolAnnotations{Title: "List projects", ReadOnlyHint: true},
	}, projects.ListProjects)

	mcpx.AddMethod(s, mcp.Tool{
		Name:        "get_project",
		Description: `Get one project by its resource name, e.g. {"name": "projects/0193..."}.`,
		Annotations: &mcp.ToolAnnotations{Title: "Get project", ReadOnlyHint: true},
	}, projects.GetProject)

	mcpx.AddMethod(s, mcp.Tool{
		Name:        "create_project",
		Description: `Create a project, e.g. {"project": {"displayName": "Website redesign", "description": "..."}}. displayName is required. Returns the new project, including its server-assigned name.`,
		Annotations: &mcp.ToolAnnotations{Title: "Create project"},
	}, projects.CreateProject)

	mcpx.AddMethod(s, mcp.Tool{
		Name: "update_project",
		Description: `Update a project's displayName and/or description, e.g. {"project": {"name": "projects/0193...", "description": "New text"}}. ` +
			`Without updateMask, only the non-empty fields you send are changed. To clear a field, set updateMask to that field (e.g. "description"). ` +
			`Include the project's etag to fail instead of overwriting someone else's change.`,
		Annotations: &mcp.ToolAnnotations{Title: "Update project"},
	}, projects.UpdateProject)

	mcpx.AddMethod(s, mcp.Tool{
		Name:        "delete_project",
		Description: `Permanently delete a project by resource name, e.g. {"name": "projects/0193..."}. This cannot be undone.`,
		Annotations: &mcp.ToolAnnotations{Title: "Delete project", DestructiveHint: &destructive},
	}, projects.DeleteProject)
}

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
func Register(s *mcp.Server, projects *service.Projects, issues *service.Issues) {
	registerProjects(s, projects)
	registerIssues(s, issues)
}

var destructive = true

func registerProjects(s *mcp.Server, projects *service.Projects) {
	mcpx.AddMethod(s, mcp.Tool{
		Name: "list_projects",
		Description: `List a workspace's projects, e.g. {"parent": "workspaces/0193..."}. Find workspaces with list_workspaces. ` +
			`Returns up to pageSize projects (default 50) and a nextPageToken; pass it as pageToken, with the same filter and orderBy, to get the next page. ` +
			`In filters, "users/me" stands for you: {"filter": "creator = \"users/me\""}. ` + service.ProjectListHelp(),
		Annotations: &mcp.ToolAnnotations{Title: "List projects", ReadOnlyHint: true},
	}, projects.ListProjects)

	mcpx.AddMethod(s, mcp.Tool{
		Name:        "get_project",
		Description: `Get one project by its resource name, e.g. {"name": "workspaces/0193.../projects/0194..."}.`,
		Annotations: &mcp.ToolAnnotations{Title: "Get project", ReadOnlyHint: true},
	}, projects.GetProject)

	mcpx.AddMethod(s, mcp.Tool{
		Name: "create_project",
		Description: `Create a project in a workspace, e.g. {"parent": "workspaces/0193...", "project": {"displayName": "Website redesign", "description": "..."}}. ` +
			`displayName is required. Find workspaces with list_workspaces. Returns the new project, including its server-assigned name.`,
		Annotations: &mcp.ToolAnnotations{Title: "Create project"},
	}, projects.CreateProject)

	mcpx.AddMethod(s, mcp.Tool{
		Name: "update_project",
		Description: `Update a project's displayName and/or description, e.g. {"project": {"name": "workspaces/0193.../projects/0194...", "description": "New text"}}. ` +
			`Without updateMask, only the non-empty fields you send are changed. To clear a field, set updateMask to that field (e.g. "description"). ` +
			`Include the project's etag to fail instead of overwriting someone else's change.`,
		Annotations: &mcp.ToolAnnotations{Title: "Update project"},
	}, projects.UpdateProject)

	mcpx.AddMethod(s, mcp.Tool{
		Name: "delete_project",
		Description: `Permanently delete a project by resource name, e.g. {"name": "workspaces/0193.../projects/0194..."}. This cannot be undone. ` +
			`Fails if the project still has issues; set "force": true to delete them with it. ` +
			`Include the project's etag to fail instead of deleting a version you haven't seen.`,
		Annotations: &mcp.ToolAnnotations{Title: "Delete project", DestructiveHint: &destructive},
	}, projects.DeleteProject)
}

// issueFields describes an issue's fields for tool descriptions, since the
// generated schemas carry no comments.
const issueFields = `Issue fields: title (required, at most 500 characters); description; ` +
	`status (STATUS_BACKLOG, STATUS_TODO, STATUS_IN_PROGRESS, STATUS_DONE or STATUS_CANCELED); ` +
	`priority (PRIORITY_UNSPECIFIED meaning none, PRIORITY_LOW, PRIORITY_MEDIUM, PRIORITY_HIGH or PRIORITY_URGENT); ` +
	`dueDate ("YYYY-MM-DD"); labels (up to 20 short tags). ` +
	`name, rank, createTime, updateTime and etag are set by the server.`

func registerIssues(s *mcp.Server, issues *service.Issues) {
	mcpx.AddMethod(s, mcp.Tool{
		Name: "list_issues",
		Description: `List a project's issues, by default in their manual order, e.g. ` +
			`{"parent": "workspaces/0193.../projects/0194...", "filter": "(status = STATUS_TODO OR status = STATUS_IN_PROGRESS) AND labels:\"bug\"", "orderBy": "priority desc"}. ` +
			`Returns up to pageSize issues (default 50) and a nextPageToken; pass it as pageToken, with the same filter and orderBy, to get the next page. ` +
			`In filters, "users/me" stands for you: {"filter": "creator = \"users/me\""}. Issues without a due date match neither < nor >; due_date = "" finds them. ` +
			service.IssueListHelp(),
		Annotations: &mcp.ToolAnnotations{Title: "List issues", ReadOnlyHint: true},
	}, issues.ListIssues)

	mcpx.AddMethod(s, mcp.Tool{
		Name:        "get_issue",
		Description: `Get one issue by its resource name, e.g. {"name": "workspaces/0193.../projects/0194.../issues/12"}.`,
		Annotations: &mcp.ToolAnnotations{Title: "Get issue", ReadOnlyHint: true},
	}, issues.GetIssue)

	mcpx.AddMethod(s, mcp.Tool{
		Name: "create_issue",
		Description: `Create an issue at the bottom of a project's order, e.g. ` +
			`{"parent": "workspaces/0193.../projects/0194...", "issue": {"title": "Fix login", "status": "STATUS_TODO", "labels": ["bug"]}}. ` +
			issueFields + ` Status defaults to STATUS_BACKLOG. ` +
			`Returns the new issue; its name ends in the issue's number within the project.`,
		Annotations: &mcp.ToolAnnotations{Title: "Create issue"},
	}, issues.CreateIssue)

	mcpx.AddMethod(s, mcp.Tool{
		Name: "update_issue",
		Description: `Update an issue's fields, e.g. {"issue": {"name": "workspaces/0193.../projects/0194.../issues/12", "status": "STATUS_DONE"}}. ` +
			issueFields + ` Without updateMask, only the non-empty fields you send are changed. ` +
			`To clear a field, list it in updateMask (e.g. "dueDate,labels") and leave it empty. ` +
			`Include the issue's etag to fail instead of overwriting someone else's change. To reorder issues, use move_issue.`,
		Annotations: &mcp.ToolAnnotations{Title: "Update issue"},
	}, issues.UpdateIssue)

	mcpx.AddMethod(s, mcp.Tool{
		Name: "move_issue",
		Description: `Move an issue directly before or after another issue in the same project, e.g. ` +
			`{"name": "workspaces/0193.../projects/0194.../issues/12", "before": "workspaces/0193.../projects/0194.../issues/3"}. Set exactly one of before or after. ` +
			`To move to the top, put it before the first issue from list_issues; to the bottom, after the last. ` +
			`Include the moved issue's etag to fail if someone else changed it. A move gives the issue a new etag.`,
		Annotations: &mcp.ToolAnnotations{Title: "Move issue"},
	}, issues.MoveIssue)

	mcpx.AddMethod(s, mcp.Tool{
		Name: "delete_issue",
		Description: `Permanently delete an issue by resource name, e.g. {"name": "workspaces/0193.../projects/0194.../issues/12"}. This cannot be undone. ` +
			`Include the issue's etag to fail instead of deleting a version you haven't seen.`,
		Annotations: &mcp.ToolAnnotations{Title: "Delete issue", DestructiveHint: &destructive},
	}, issues.DeleteIssue)
}

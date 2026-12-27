-- Projects now live in workspaces, and their names say which:
-- "workspaces/{workspace}/projects/{project}". Projects from before keep their
-- old names ("projects/{project}") and an empty workspace until
-- `pm-server adopt-projects` moves them into one; until then the API cannot
-- reach them.
ALTER TABLE projects ADD COLUMN workspace TEXT NOT NULL DEFAULT '';
CREATE INDEX projects_by_workspace ON projects (workspace, name);

-- The user who created each project and issue: "users/{user}", or '' for
-- those created before users existed.
ALTER TABLE projects ADD COLUMN creator TEXT NOT NULL DEFAULT '';
ALTER TABLE issues ADD COLUMN creator TEXT NOT NULL DEFAULT '';

-- Lists sort a parent's records by any of these fields, then by name.
CREATE INDEX projects_by_display_name ON projects (workspace, display_name, name);
CREATE INDEX projects_by_create_time ON projects (workspace, create_time, name);
CREATE INDEX projects_by_update_time ON projects (workspace, update_time, name);
CREATE INDEX issues_by_title ON issues (project, title, name);
CREATE INDEX issues_by_status ON issues (project, status, name);
CREATE INDEX issues_by_priority ON issues (project, priority, name);
CREATE INDEX issues_by_due_date ON issues (project, due_date, name);
CREATE INDEX issues_by_create_time ON issues (project, create_time, name);
CREATE INDEX issues_by_update_time ON issues (project, update_time, name);

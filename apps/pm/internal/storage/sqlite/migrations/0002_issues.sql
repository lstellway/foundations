-- Issue numbers count up per project and are never reused.
ALTER TABLE projects ADD COLUMN last_issue_number INTEGER NOT NULL DEFAULT 0;

CREATE TABLE issues (
    name        TEXT    PRIMARY KEY, -- "{project}/issues/{number}"
    project     TEXT    NOT NULL REFERENCES projects (name) ON DELETE CASCADE,
    title       TEXT    NOT NULL,
    description TEXT    NOT NULL,
    status      INTEGER NOT NULL, -- pm.v1.Issue.Status value
    priority    INTEGER NOT NULL, -- pm.v1.Issue.Priority value
    due_date    TEXT    NOT NULL, -- "YYYY-MM-DD", or "" when unset
    labels      TEXT    NOT NULL, -- JSON array of strings
    rank        TEXT    NOT NULL,
    create_time INTEGER NOT NULL, -- Unix nanoseconds, UTC
    update_time INTEGER NOT NULL, -- Unix nanoseconds, UTC
    etag        TEXT    NOT NULL,
    UNIQUE (project, rank) -- Also the index for listing a project in order.
) STRICT;

CREATE TABLE users (
    name         TEXT    PRIMARY KEY, -- "users/{user}"
    display_name TEXT    NOT NULL,
    email        TEXT    NOT NULL UNIQUE, -- lower case
    admin        INTEGER NOT NULL, -- 0 or 1
    state        INTEGER NOT NULL, -- accounts.v1.User.State value
    create_time  INTEGER NOT NULL, -- Unix nanoseconds, UTC
    update_time  INTEGER NOT NULL, -- Unix nanoseconds, UTC
    etag         TEXT    NOT NULL
) STRICT;

CREATE TABLE workspaces (
    name         TEXT    PRIMARY KEY, -- "workspaces/{workspace}"
    display_name TEXT    NOT NULL,
    create_time  INTEGER NOT NULL, -- Unix nanoseconds, UTC
    update_time  INTEGER NOT NULL, -- Unix nanoseconds, UTC
    etag         TEXT    NOT NULL
) STRICT;

CREATE TABLE members (
    name        TEXT    PRIMARY KEY, -- "{workspace}/members/{user ID}"
    workspace   TEXT    NOT NULL REFERENCES workspaces (name) ON DELETE CASCADE,
    user_name   TEXT    NOT NULL REFERENCES users (name),
    role        INTEGER NOT NULL, -- accounts.v1.Member.Role value
    create_time INTEGER NOT NULL, -- Unix nanoseconds, UTC
    update_time INTEGER NOT NULL, -- Unix nanoseconds, UTC
    etag        TEXT    NOT NULL
) STRICT;
CREATE INDEX members_by_workspace ON members (workspace, name);
CREATE INDEX members_by_user ON members (user_name, workspace);

CREATE TABLE api_keys (
    name          TEXT    PRIMARY KEY, -- "{user}/apiKeys/{key ID}"
    user_name     TEXT    NOT NULL REFERENCES users (name),
    display_name  TEXT    NOT NULL,
    read_only     INTEGER NOT NULL, -- 0 or 1
    secret_hash   TEXT    NOT NULL UNIQUE, -- hex SHA-256 of the secret
    expire_time   INTEGER, -- Unix nanoseconds, UTC; NULL for never
    last_use_time INTEGER, -- Unix nanoseconds, UTC; NULL if never used
    create_time   INTEGER NOT NULL, -- Unix nanoseconds, UTC
    etag          TEXT    NOT NULL
) STRICT;
CREATE INDEX api_keys_by_user ON api_keys (user_name, name);

-- Lists sort a parent's records by any of these fields, then by name.
CREATE INDEX users_by_display_name ON users (display_name, name);
CREATE INDEX users_by_create_time ON users (create_time, name);
CREATE INDEX users_by_update_time ON users (update_time, name);
CREATE INDEX members_by_role ON members (workspace, role, name);

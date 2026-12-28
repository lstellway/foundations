CREATE TABLE passwords (
    user_name TEXT PRIMARY KEY REFERENCES users (name),
    hash      TEXT NOT NULL -- argon2id, in PHC string format
) STRICT;

CREATE TABLE sessions (
    name          TEXT    PRIMARY KEY, -- "{user}/sessions/{session ID}"
    user_name     TEXT    NOT NULL REFERENCES users (name),
    user_agent    TEXT    NOT NULL,
    secret_hash   TEXT    NOT NULL UNIQUE, -- hex SHA-256 of the secret
    create_time   INTEGER NOT NULL, -- Unix nanoseconds, UTC
    last_use_time INTEGER NOT NULL, -- Unix nanoseconds, UTC
    expire_time   INTEGER NOT NULL, -- Unix nanoseconds, UTC
    etag          TEXT    NOT NULL
) STRICT;
CREATE INDEX sessions_by_user ON sessions (user_name, name);
CREATE INDEX sessions_by_create_time ON sessions (user_name, create_time, name);
CREATE INDEX sessions_by_last_use_time ON sessions (user_name, last_use_time, name);
CREATE INDEX sessions_by_expire_time ON sessions (expire_time);

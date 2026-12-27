CREATE TABLE projects (
    name         TEXT PRIMARY KEY,
    display_name TEXT    NOT NULL,
    description  TEXT    NOT NULL,
    create_time  INTEGER NOT NULL, -- Unix nanoseconds, UTC
    update_time  INTEGER NOT NULL, -- Unix nanoseconds, UTC
    etag         TEXT    NOT NULL
) STRICT;

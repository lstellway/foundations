CREATE TABLE password_links (
    user_name   TEXT    PRIMARY KEY REFERENCES users (name),
    secret_hash TEXT    NOT NULL UNIQUE, -- hex SHA-256 of the secret
    expire_time INTEGER NOT NULL -- Unix nanoseconds, UTC
) STRICT;

-- Schema version 2: login. Only additions, so no row is touched and a release
-- without login still reads the database.

-- The subject of the person's account at the identity provider, NULL until linked.
ALTER TABLE person ADD COLUMN account TEXT;
CREATE UNIQUE INDEX person_account ON person(account) WHERE account IS NOT NULL;

-- Web logins. Only the hash of the cookie's token is stored.
CREATE TABLE session (
    token_hash TEXT PRIMARY KEY,
    account    TEXT NOT NULL,
    expires_at TEXT NOT NULL -- UTC, RFC 3339
);

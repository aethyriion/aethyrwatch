-- Every statement can run again: the panel applies this file at each start.

CREATE TABLE IF NOT EXISTS servers (
  name            text PRIMARY KEY,
  label           text NOT NULL,
  token_hash      bytea NOT NULL,
  token_made      timestamptz NOT NULL DEFAULT now(),
  status          jsonb,       -- the last status, for when the agent does not answer
  status_at       timestamptz, -- null: the agent never connected
  accounts        integer
);
ALTER TABLE servers ADD COLUMN IF NOT EXISTS public boolean NOT NULL DEFAULT false; -- on the public page

CREATE TABLE IF NOT EXISTS sessions (
  id_hash  bytea PRIMARY KEY, -- SHA-256 of the cookie
  name     text NOT NULL,
  role     text NOT NULL CHECK (role IN ('admin', 'moderator')),
  csrf     text NOT NULL,
  seen     timestamptz NOT NULL DEFAULT now(),
  expires  timestamptz NOT NULL,
  subject  text NOT NULL,     -- who it is to the sign-in service
  sid      text NOT NULL,     -- its session there, or empty
  token    bytea NOT NULL,    -- the access token, which only the cookie can open
  checked  timestamptz NOT NULL DEFAULT now() -- when the sign-in service last confirmed the person's groups
);

-- What the servers' counters gained, minute by minute.
CREATE TABLE IF NOT EXISTS gains (
  server   text NOT NULL REFERENCES servers (name) ON DELETE CASCADE,
  minute   timestamptz NOT NULL,
  ticks    bigint NOT NULL,
  skipped  bigint NOT NULL,
  refused  bigint NOT NULL,
  PRIMARY KEY (server, minute)
);

CREATE TABLE IF NOT EXISTS operations (
  server  text NOT NULL REFERENCES servers (name) ON DELETE CASCADE,
  id      text NOT NULL,
  began   timestamptz NOT NULL,
  over    boolean NOT NULL DEFAULT false,
  record  jsonb NOT NULL, -- the agent's record, the steps with their times, and the matches it waited for
  PRIMARY KEY (server, id)
);
CREATE INDEX IF NOT EXISTS operations_newest ON operations (server, began DESC);

CREATE TABLE IF NOT EXISTS backups (
  server   text NOT NULL REFERENCES servers (name) ON DELETE CASCADE,
  name     text NOT NULL,
  size     bigint NOT NULL,
  sha256   text NOT NULL,
  created  timestamptz NOT NULL,
  PRIMARY KEY (server, name)
);

-- The labels of images, by digest: a digest never changes what it means.
CREATE TABLE IF NOT EXISTS images (
  digest  text PRIMARY KEY,
  size    bigint NOT NULL,
  label   text NOT NULL -- empty: the image has none
);

-- Who did what. A row for the request comes before the action, one for its result after it.
CREATE TABLE IF NOT EXISTS audit (
  seq      bigint PRIMARY KEY,
  at       timestamptz NOT NULL,
  actor    text NOT NULL,
  role     text NOT NULL,
  server   text NOT NULL, -- empty: the panel itself
  action   text NOT NULL,
  text     text NOT NULL,
  detail   text NOT NULL,
  result   text NOT NULL CHECK (result IN ('asked', 'ok', 'failed', 'unknown')),
  request  bigint NOT NULL, -- the seq of the request that this is the result of, or 0
  mac      bytea NOT NULL   -- HMAC-SHA-256 of the row before's mac and this row
);
ALTER TABLE audit ADD COLUMN IF NOT EXISTS subject text NOT NULL DEFAULT ''; -- who the actor is to the sign-in service
ALTER TABLE audit DROP CONSTRAINT IF EXISTS audit_role_check,
  ADD CONSTRAINT audit_role_check CHECK (role IN ('admin', 'moderator', 'agent', 'visitor'));
CREATE UNIQUE INDEX IF NOT EXISTS audit_result ON audit (request) WHERE request <> 0;

CREATE OR REPLACE FUNCTION audit_is_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  RAISE EXCEPTION 'the audit log can only grow';
END $$;
CREATE OR REPLACE TRIGGER audit_append_only BEFORE UPDATE OR DELETE OR TRUNCATE ON audit
  FOR EACH STATEMENT EXECUTE FUNCTION audit_is_append_only();

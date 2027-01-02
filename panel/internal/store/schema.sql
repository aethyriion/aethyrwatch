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
-- What the panel's addresses have: it never changes, and says nothing of the region or the name. Each row gets its own.
ALTER TABLE servers ADD COLUMN IF NOT EXISTS id text NOT NULL UNIQUE DEFAULT left(replace(gen_random_uuid()::text, '-', ''), 12);
ALTER TABLE servers ADD COLUMN IF NOT EXISTS temporary boolean NOT NULL DEFAULT false; -- it comes and goes, as the test server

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

-- How far each player got over time, for the dashboards. All of it goes with the account.
CREATE TABLE IF NOT EXISTS players (
  server       text NOT NULL REFERENCES servers (name) ON DELETE CASCADE,
  account      text NOT NULL,
  shown        text NOT NULL,     -- the name other players see
  first_seen   timestamptz,       -- null: was there before this history began
  last_online  timestamptz,
  missing      integer NOT NULL DEFAULT 0, -- in how many complete answers in a row it was not
  PRIMARY KEY (server, account)
);

-- A row only when something changed, and at most one an hour: the last state of that hour.
CREATE TABLE IF NOT EXISTS player_history (
  server   text NOT NULL,
  account  text NOT NULL,
  hour     timestamptz NOT NULL,
  at       timestamptz NOT NULL,
  stats    jsonb NOT NULL,        -- wire.Stats
  PRIMARY KEY (server, account, hour),
  FOREIGN KEY (server, account) REFERENCES players ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS player_sessions (
  server   text NOT NULL,
  account  text NOT NULL,
  began    timestamptz NOT NULL,
  seen     timestamptz NOT NULL,
  state    text NOT NULL,         -- menu, queue or match, when last seen
  hero     text NOT NULL,
  PRIMARY KEY (server, account, began),
  FOREIGN KEY (server, account) REFERENCES players ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS player_sessions_seen ON player_sessions (server, seen);

-- What staff changed on a player's progress, to mark it on the graphs.
CREATE TABLE IF NOT EXISTS player_edits (
  server   text NOT NULL,
  account  text NOT NULL,
  at       timestamptz NOT NULL DEFAULT now(),
  text     text NOT NULL,
  FOREIGN KEY (server, account) REFERENCES players ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS player_edits_account ON player_edits (server, account, at);

-- All that Grafana may read. Its role has no right on the tables themselves.
CREATE SCHEMA IF NOT EXISTS stats;
CREATE OR REPLACE VIEW stats.players AS SELECT server, account, shown, first_seen, last_online FROM players;
CREATE OR REPLACE VIEW stats.history AS SELECT server, account, at,
  (stats->>'level')::bigint AS level, (stats->>'experience')::bigint AS experience, (stats->>'credits')::bigint AS credits,
  (stats->>'comp_points')::bigint AS comp_points, (stats->>'league_tokens')::bigint AS league_tokens, (stats->>'season')::bigint AS season,
  (stats->>'endorsement_score')::float8 AS endorsement_score, (stats->>'achievements')::bigint AS achievements,
  stats->'ratings' AS ratings, stats->'season_high' AS season_high, stats->'matches' AS matches, stats->'wins' AS wins, stats->'skill' AS skill
  FROM player_history;
CREATE OR REPLACE VIEW stats.sessions AS SELECT server, account, began, seen, state, hero, seen > now() - interval '3 minutes' AS online FROM player_sessions;
CREATE OR REPLACE VIEW stats.edits AS SELECT server, account, at, text FROM player_edits;
DO $$
BEGIN
  IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'grafana') THEN
    EXECUTE format('GRANT CONNECT ON DATABASE %I TO grafana', current_database()); -- CloudNativePG takes it from everybody
    GRANT USAGE ON SCHEMA stats TO grafana;
    GRANT SELECT ON ALL TABLES IN SCHEMA stats TO grafana;
  END IF;
END $$;

CREATE TABLE trakt_token (
    id smallint PRIMARY KEY CHECK (id = 1),
    access_token text NOT NULL,
    refresh_token text NOT NULL,
    expires_at timestamptz NOT NULL
);

CREATE TABLE show_map (
    imdb text PRIMARY KEY,
    trakt_id bigint NOT NULL,
    fetched_at timestamptz NOT NULL
);

CREATE TABLE episode_map (
    video_id text PRIMARY KEY,
    imdb text NOT NULL REFERENCES show_map (imdb) ON DELETE CASCADE,
    trakt_episode_id bigint NOT NULL UNIQUE,
    trakt_season integer NOT NULL,
    trakt_number integer NOT NULL,
    matched_by text NOT NULL
);

CREATE INDEX episode_map_imdb ON episode_map (imdb);

CREATE TABLE pair_state (
    key text PRIMARY KEY,
    kind text NOT NULL,
    trakt_id bigint NOT NULL DEFAULT 0,
    watched boolean NOT NULL,
    trakt_plays integer NOT NULL DEFAULT 0,
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE stremio_snapshot (
    id text PRIMARY KEY,
    mtime timestamptz NOT NULL,
    ticks text[] NOT NULL DEFAULT '{}',
    time_offset bigint NOT NULL DEFAULT 0,
    video_id text NOT NULL DEFAULT '',
    removed boolean NOT NULL DEFAULT false
);

CREATE TABLE meta (
    key text PRIMARY KEY,
    value text NOT NULL
);

CREATE TABLE kitsu_state (
    id text PRIMARY KEY,
    marks text[] NOT NULL DEFAULT '{}',
    pending text[] NOT NULL DEFAULT '{}',
    trakt text[] NOT NULL DEFAULT '{}',
    updated_at timestamptz NOT NULL DEFAULT now()
);

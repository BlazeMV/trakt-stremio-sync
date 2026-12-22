CREATE TABLE ignored (key text PRIMARY KEY, added_at timestamptz NOT NULL);
CREATE TABLE issues (
    key text PRIMARY KEY,
    grp text NOT NULL,
    line text NOT NULL,
    first_seen_at timestamptz NOT NULL,
    alerted_at timestamptz
);

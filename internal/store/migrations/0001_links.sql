-- Links between Meadowboard items and GitHub issues.
CREATE TABLE links (
    item_id     uuid PRIMARY KEY,
    project_id  uuid NOT NULL,
    issue_key   text NOT NULL UNIQUE,
    issue_url   text NOT NULL,
    state       text NOT NULL CHECK (state IN ('pending', 'linked', 'rejected', 'unlinked')),
    synced      jsonb NOT NULL,
    proposed    jsonb,
    updated_at  timestamptz NOT NULL
);

CREATE INDEX links_project_id ON links (project_id);

-- Open proposals the app made for a link.
CREATE TABLE link_proposals (
    proposal_id uuid PRIMARY KEY,
    item_id     uuid NOT NULL REFERENCES links ON DELETE CASCADE,
    fields      text[] NOT NULL,
    position    integer NOT NULL
);

CREATE INDEX link_proposals_item_id ON link_proposals (item_id);

-- Comments already copied, by a key the syncer chooses.
CREATE TABLE copied_comments (
    key        text PRIMARY KEY,
    created_at timestamptz NOT NULL
);

-- The position in Meadowboard's event feed.
CREATE TABLE feed_cursor (
    id  integer PRIMARY KEY CHECK (id = 1),
    seq bigint NOT NULL
);

-- Pull requests, branches and commits that name an item.
CREATE TABLE dev_links (
    item_id    uuid NOT NULL,
    kind       text NOT NULL CHECK (kind IN ('pull_request', 'branch', 'commit')),
    repository text NOT NULL,
    ref        text NOT NULL,
    url        text NOT NULL,
    title      text NOT NULL,
    state      text NOT NULL,
    updated_at timestamptz NOT NULL,
    PRIMARY KEY (item_id, kind, repository, ref)
);

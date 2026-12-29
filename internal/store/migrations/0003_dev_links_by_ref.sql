-- Finds the links of one pull request when it changes.
CREATE INDEX dev_links_by_ref ON dev_links (repository, ref);

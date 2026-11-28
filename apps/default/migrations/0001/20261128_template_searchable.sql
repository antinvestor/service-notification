-- TemplateSearch and Search filter on a full-text `searchable` column
-- (searchable @@ websearch_to_tsquery('english', ?)), but no migration ever
-- created it, so every search with a text query failed with SQLSTATE 42703.
--
-- Templates: the name is indexed both whole and split on . _ - / : so a
-- dotted name like "template.opportunities.matches.ready" matches the full
-- name and each segment ("matches"). String values in extra are indexed at
-- lower weight. A generated STORED column backfills existing rows when it is
-- added and stays current on every write; templates is a small table.
SET LOCAL lock_timeout = '10s';

ALTER TABLE templates
    ADD COLUMN IF NOT EXISTS searchable tsvector GENERATED ALWAYS AS (
        setweight(to_tsvector('english', coalesce(name, '')), 'A') ||
        setweight(to_tsvector('english', translate(coalesce(name, ''), '._-/:', '     ')), 'A') ||
        setweight(jsonb_to_tsvector('english', coalesce(extra, '{}'::jsonb), '["string"]'), 'C')
    ) STORED;

CREATE INDEX IF NOT EXISTS idx_templates_searchable ON templates USING GIN (searchable);

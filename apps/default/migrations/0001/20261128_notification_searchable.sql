-- Search (notifications) filters on the same missing `searchable` column as
-- TemplateSearch (see 20261128_template_searchable.sql).
--
-- Indexed: the notification id, transient id and provider external id
-- (the fields the pre-full-text search matched), then the message body at
-- lower weight. The body is capped so a very large message cannot exceed
-- the 1 MB tsvector limit and fail the insert.
--
-- Adding a STORED generated column rewrites the table under an ACCESS
-- EXCLUSIVE lock; lock_timeout makes the setup Job fail fast (and retry)
-- instead of queueing live writers behind it.
SET LOCAL lock_timeout = '10s';

ALTER TABLE notifications
    ADD COLUMN IF NOT EXISTS searchable tsvector GENERATED ALWAYS AS (
        setweight(to_tsvector('english',
            coalesce(id, '') || ' ' || coalesce(transient_id, '') || ' ' || coalesce(external_id, '')), 'A') ||
        setweight(to_tsvector('english', left(coalesce(message, ''), 20000)), 'B')
    ) STORED;

CREATE INDEX IF NOT EXISTS idx_notifications_searchable ON notifications USING GIN (searchable);

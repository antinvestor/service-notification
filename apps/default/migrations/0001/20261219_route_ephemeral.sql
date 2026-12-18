-- Routes whose notifications are conversation traffic (chat) are marked ephemeral; the
-- retention job deletes their notifications and statuses once they are old enough.
--
-- The retention indexes (notifications by route and age, statuses by notification) are
-- not here: they are built after the migration transaction with CREATE INDEX
-- CONCURRENTLY (repository.finishRetentionIndexes), so live traffic keeps running.
SET LOCAL lock_timeout = '10s';

ALTER TABLE routes ADD COLUMN IF NOT EXISTS ephemeral boolean NOT NULL DEFAULT false;

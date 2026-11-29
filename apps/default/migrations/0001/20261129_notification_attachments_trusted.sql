-- Whether the sender was trusted to send attachments (an internal or service caller).
-- Set by the server at Send; integrations attach nothing to notifications without it.
SET LOCAL lock_timeout = '10s';

ALTER TABLE notifications ADD COLUMN IF NOT EXISTS attachments_trusted boolean NOT NULL DEFAULT false;

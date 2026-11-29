-- Server-side routing markers for at-most-one routing and the routing sweeper.
--
-- routing_claimed_at: when routing was last claimed (save, Release or sweeper).
-- routed_at:          when a routing step handed the notification to delivery, or a
--                     final status ended it. Set once; a duplicate routing step stops.
-- routing_attempts:   number of claims; the sweeper gives up after a few.
--
-- The index serves the sweeper's query (released, not routed, recently released).
-- Frame runs migrations in a transaction, so it is built non-concurrently; the
-- table is small enough today that the brief lock is acceptable.
SET LOCAL lock_timeout = '10s';

ALTER TABLE notifications ADD COLUMN IF NOT EXISTS routing_claimed_at timestamptz;
ALTER TABLE notifications ADD COLUMN IF NOT EXISTS routed_at timestamptz;
ALTER TABLE notifications ADD COLUMN IF NOT EXISTS routing_attempts integer NOT NULL DEFAULT 0;

-- Existing notifications that were routed, or ended, before the markers existed.
UPDATE notifications SET routed_at = modified_at
WHERE routed_at IS NULL AND (COALESCE(route_id, '') <> '' OR state IN (2, 3, 4));

CREATE INDEX IF NOT EXISTS idx_notifications_routing_pending ON notifications (released_at)
    WHERE released_at IS NOT NULL AND routed_at IS NULL AND deleted_at IS NULL;

-- Server-side routing markers for at-most-one routing and the routing sweeper.
--
-- routing_claimed_at: when routing was last claimed (save, Release or sweeper).
-- routed_at:          when a routing step handed the notification to delivery, or a
--                     final status ended it. Set once; a duplicate routing step stops.
-- routing_attempts:   number of routing steps emitted; the sweeper gives up after a few.
--
-- The columns are added before AutoMigrate, under a lock timeout, by
-- repository.addRoutingMarkerColumns; the ADD COLUMN statements here only cover a
-- database migrated without it.
SET LOCAL lock_timeout = '10s';

ALTER TABLE notifications ADD COLUMN IF NOT EXISTS routing_claimed_at timestamptz;
ALTER TABLE notifications ADD COLUMN IF NOT EXISTS routed_at timestamptz;
ALTER TABLE notifications ADD COLUMN IF NOT EXISTS routing_attempts integer NOT NULL DEFAULT 0;

-- Notifications that got past routing before the markers existed, judged by their
-- current status: delivery started or ended (IN_PROCESS, FAILED, SUCCESSFUL), or the
-- routing step recorded its "routed_for_queue" status. Not route_id or state: Release
-- sets ACTIVE before routing runs, and inbound sends carry their route id from the
-- client, so those rows still have a routing step to run.
-- Cost: one pass over notifications joined to their current status; rows touched are
-- locked until the migration commits.
UPDATE notifications n SET routed_at = n.modified_at
FROM notification_statuses s
WHERE n.routed_at IS NULL AND s.id = n.status_id
  AND (s.status IN (2, 3, 4) OR s.extra ->> 'step' = 'routed_for_queue');

-- Serves the sweeper. Frame runs migrations in a transaction, so it is built
-- non-concurrently; the table is small enough today that the brief lock is acceptable.
CREATE INDEX IF NOT EXISTS idx_notifications_routing_pending ON notifications (released_at)
    WHERE released_at IS NOT NULL AND routed_at IS NULL AND deleted_at IS NULL;

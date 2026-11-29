-- Server-side routing markers for at-most-one routing and the routing sweeper.
--
-- routing_claimed_at: when routing was last claimed (save, Release or sweeper).
-- routed_at:          when a routing step handed the notification to delivery, or a
--                     final status ended it. Set once; a duplicate routing step stops.
-- routing_attempts:   number of routing steps emitted; the sweeper gives up after a few.
-- routing_claimed:    routing was claimed at least once (false on rows from before).
--
-- The columns are added before AutoMigrate, under a lock timeout, by
-- repository.addRoutingMarkerColumns; these statements only cover a database migrated
-- without it. The backfill of routed_at for existing rows and the sweeper's index are
-- not here: they run after the migration transaction, in short batches and with
-- CREATE INDEX CONCURRENTLY (repository.finishRoutingMarkers), so live traffic keeps
-- running while they do.
SET LOCAL lock_timeout = '10s';

ALTER TABLE notifications ADD COLUMN IF NOT EXISTS routing_claimed_at timestamptz;
ALTER TABLE notifications ADD COLUMN IF NOT EXISTS routed_at timestamptz;
ALTER TABLE notifications ADD COLUMN IF NOT EXISTS routing_attempts bigint NOT NULL DEFAULT 0;
ALTER TABLE notifications ADD COLUMN IF NOT EXISTS routing_claimed boolean NOT NULL DEFAULT false;

-- 0012_events_failure_state.sql
-- A failed event is locked: failed_at is set, nothing claims or republishes it again, and it says why. first_failed_at
-- and failure_reason feed the event.failed notice (docs/events.md). requeued_count counts manual requeues.
ALTER TABLE events
    ADD COLUMN first_failed_at timestamptz,
    ADD COLUMN failure_reason text CHECK (failure_reason IN ('permanent', 'retries_exhausted')),
    ADD COLUMN requeued_count integer NOT NULL DEFAULT 0 CHECK (requeued_count >= 0),
    ADD CONSTRAINT events_failed_has_reason CHECK (failed_at IS NULL OR failure_reason IS NOT NULL);

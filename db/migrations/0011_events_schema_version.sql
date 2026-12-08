-- 0011_events_schema_version.sql
-- Every event carries the version of its payload contract. Handlers read it from the envelope, not from the payload,
-- so a payload shape can change under a new version while old events still drain. See docs/events.md.
ALTER TABLE events ADD COLUMN schema_version integer NOT NULL DEFAULT 1 CHECK (schema_version >= 1);

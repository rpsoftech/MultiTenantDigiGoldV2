-- 0038_sip_run_retry.sql
-- A debit that could not be finished goes to the back of the line, and one that keeps failing waits before the next
-- try, so that stuck runs cannot keep other customers and other shops from being debited.
--   next_attempt_at  not tried again before this time. NULL: not tried yet, due at scheduled_for.
--   error_count      tries in a row that ended in an error. Kept apart from attempts, which counts the market waits and
--                    the credit retries.
ALTER TABLE sip_runs
    ADD COLUMN next_attempt_at timestamptz,
    ADD COLUMN error_count     integer NOT NULL DEFAULT 0;

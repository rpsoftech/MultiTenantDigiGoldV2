-- 0009_sip.sql
-- SIP scheduler: recurring purchases on weekdays.
--
--   * sips and sip_runs exist since 0001. This file makes them usable: provider neutral mandate columns, shape
--     checks for each frequency, a run state machine, and a narrow scan policy for the scheduler.
--   * A run is one planned debit, unique per (sip, scheduled_for). Creating the run and moving the sip to its next
--     occurrence happen in one transaction, so a scheduler that runs twice, or on two machines, plans each debit once.
--   * outcome is the state of a run:
--       scheduled        planned, reminder sent, not debited yet
--       charging         the mandate debit was asked for; the provider call is repeated under the same key until it answers
--       refunding        money was collected but the metal could not be credited; the refund is repeated until it is done
--       success          debited and credited (transaction_id is set)
--       failed           the debit failed; counts towards the three strikes
--       skipped_holiday  fixed price tenant, market holiday: no debit, no strike
--       skipped_market   dynamic tenant, no usable vendor rate for too long: no debit, no strike
--       skipped_late     the run was found long after its time (scheduler was down): no debit, no strike
--       skipped_inactive the sip was paused or cancelled before the debit: no debit, no strike
--   * Money is paise, metal is milligrams. The scan policy exposes only ids to the scheduler, like events.

-- Provider neutral mandate reference. Existing rows (none are written by code yet) were all Razorpay.
ALTER TABLE sips RENAME COLUMN razorpay_mandate_ref TO provider_mandate_ref;
ALTER TABLE sips
    ADD COLUMN payment_provider  text,
    ADD COLUMN idempotency_key   text,
    ADD COLUMN updated_at        timestamptz NOT NULL DEFAULT now(),
    ADD COLUMN cancelled_at      timestamptz,
    ADD COLUMN cancel_reason     text;

ALTER TABLE sips
    ADD CONSTRAINT sips_amount_positive CHECK (amount_paise > 0),
    ADD CONSTRAINT sips_failure_count_range CHECK (failure_count BETWEEN 0 AND 3),
    ADD CONSTRAINT sips_provider_format CHECK (payment_provider IS NULL OR payment_provider ~ '^[a-z][a-z0-9_]*$'),
    -- daily: no day; weekly: a weekday; monthly: a day of the month that exists in every month.
    ADD CONSTRAINT sips_frequency_shape CHECK (
        (frequency = 'daily'   AND day_of_week IS NULL     AND day_of_month IS NULL) OR
        (frequency = 'weekly'  AND day_of_week IS NOT NULL AND day_of_month IS NULL) OR
        (frequency = 'monthly' AND day_of_week IS NULL     AND day_of_month BETWEEN 1 AND 28)),
    ADD CONSTRAINT sips_active_has_next_run CHECK (status <> 'active' OR next_run_at IS NOT NULL),
    ADD CONSTRAINT sips_cancelled_has_reason CHECK (status <> 'cancelled' OR (cancelled_at IS NOT NULL AND cancel_reason IS NOT NULL)),
    ADD CONSTRAINT sips_key_unique UNIQUE (tenant_id, idempotency_key);

ALTER TABLE sip_runs
    ADD COLUMN uuid                uuid NOT NULL UNIQUE DEFAULT uuidv7(),
    ADD COLUMN amount_paise        bigint NOT NULL DEFAULT 0,
    ADD COLUMN attempts            integer NOT NULL DEFAULT 0,
    ADD COLUMN failure_reason      text,
    ADD COLUMN payment_provider    text,
    ADD COLUMN provider_payment_id text,
    ADD COLUMN completed_at        timestamptz,
    ADD COLUMN updated_at          timestamptz NOT NULL DEFAULT now();
ALTER TABLE sip_runs ALTER COLUMN amount_paise DROP DEFAULT;

ALTER TABLE sip_runs
    ADD CONSTRAINT sip_runs_outcome_known CHECK (outcome IN (
        'scheduled', 'charging', 'refunding', 'success', 'failed',
        'skipped_holiday', 'skipped_market', 'skipped_late', 'skipped_inactive')),
    ADD CONSTRAINT sip_runs_success_has_transaction CHECK (outcome <> 'success' OR transaction_id IS NOT NULL),
    ADD CONSTRAINT sip_runs_amount_positive CHECK (amount_paise > 0) NOT VALID,
    ADD CONSTRAINT sip_runs_provider_format CHECK (payment_provider IS NULL OR payment_provider ~ '^[a-z][a-z0-9_]*$');

-- One transaction belongs to at most one run.
CREATE UNIQUE INDEX sip_runs_transaction_once ON sip_runs (transaction_id) WHERE transaction_id IS NOT NULL;
-- The scheduler looks for runs that are not finished.
CREATE INDEX sip_runs_open ON sip_runs (scheduled_for) WHERE outcome IN ('scheduled', 'charging', 'refunding');
CREATE INDEX sip_runs_by_sip ON sip_runs (sip_id, scheduled_for DESC);
CREATE INDEX sips_customer ON sips (tenant_id, customer_id, created_at DESC);

-- The scheduler must find due work of every tenant. This lets a transaction read sips and runs when app.sip_scan is
-- 'on'. The scheduler reads only tenant ids and uuids, then does the work in normal tenant scoped transactions.
CREATE POLICY sip_scan ON sips FOR SELECT USING (current_setting('app.sip_scan', true) = 'on');
CREATE POLICY sip_scan ON sip_runs FOR SELECT USING (current_setting('app.sip_scan', true) = 'on');

-- name: LockCustomerRequests :exec
-- Serialises the withdrawal requests of one customer across metals: a transaction level advisory lock keyed by the
-- tenant and the customer. The wallet lock only covers one metal, so without this a gold and a silver request made
-- at the same moment would both be judged against the same count of requests of the day.
SELECT pg_advisory_xact_lock(hashtextextended('withdrawal_requests:' || $1::bigint::text || ':' || $2::bigint::text, 0));

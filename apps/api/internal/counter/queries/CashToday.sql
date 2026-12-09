-- name: CashToday :one
-- Cash handed over by one customer on the Indian day ($2 falls in): confirmed credits, and optionally requests
-- that still wait for their code. Discounts are not cash.
SELECT COALESCE(SUM(amount_paise - discount_paise), 0)::bigint
FROM counter_credit_requests
WHERE customer_id = $1
  AND (
        (status = 'confirmed' AND (confirmed_at AT TIME ZONE 'Asia/Kolkata')::date = ($2::timestamptz AT TIME ZONE 'Asia/Kolkata')::date)
     OR ($3::boolean AND status = 'pending' AND otp_expires_at > $2::timestamptz
         AND (created_at AT TIME ZONE 'Asia/Kolkata')::date = ($2::timestamptz AT TIME ZONE 'Asia/Kolkata')::date)
  );

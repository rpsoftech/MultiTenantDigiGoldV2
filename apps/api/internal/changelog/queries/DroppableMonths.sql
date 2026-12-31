-- name: DroppableMonths :many
-- Months older than the current one and the keep_months before it that still have a partition, oldest first.
SELECT month::date AS month FROM changelog.droppable_months(sqlc.arg(keep_months)::int);

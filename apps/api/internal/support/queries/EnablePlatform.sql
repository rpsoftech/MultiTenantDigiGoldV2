-- name: EnablePlatform :exec
-- Marks the transaction as a platform support session: the platform policies of the support tables apply to it (rows
-- raised to the platform only). The value dies with the transaction.
SELECT set_config('app.support_platform', 'on', true);

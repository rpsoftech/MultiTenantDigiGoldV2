-- name: EnablePlatform :exec
-- Opens the platform policies (0034) for this transaction only.
SELECT set_config('app.platform', 'on', true);

-- name: RLSActive :one
-- A role that row-level security filters would see no rows and every check would pass on nothing.
SELECT row_security_active('changelog.row_versions') OR row_security_active('changelog.entries')
    OR row_security_active('changelog.shipments');

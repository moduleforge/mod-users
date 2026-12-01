-- Queries over mod_users.app_client_origins: the registered browser origins of
-- a client app. Written by the host only.

-- name: CreateAppClientOrigin :one
-- origin must be a bare lowercase scheme://host[:port] (app_client_origins_origin_format
-- CHECK, SQLSTATE 23514); a repeated (app, origin) violates
-- app_client_origins_app_origin_uq (23505). http is permitted only for localhost,
-- 127.0.0.1 and their subdomains under .localhost; https is required for every
-- other host.
INSERT INTO mod_users.app_client_origins (app_id, origin)
VALUES ($1, $2)
RETURNING *;

-- name: DeleteAppClientOrigin :execrows
DELETE FROM mod_users.app_client_origins
WHERE app_id = $1 AND origin = $2;

-- name: ListAppClientOrigins :many
SELECT * FROM mod_users.app_client_origins
WHERE app_id = $1
ORDER BY origin;

-- name: AppClientOriginExists :one
-- Whether an unarchived app registered the origin, for the CORS allow-list (an
-- app's archived_at lives on its entities row).
SELECT mod_users.app_client_origin_is_live(@origin::text) AS registered;

-- name: GetAppClientOriginBySlug :one
-- The registration of an origin for the app with the given slug; no row when
-- the app does not exist or has not registered the origin.
SELECT * FROM mod_users.app_client_origin_for_slug(@app_slug::text, @origin::text);

-- name: AnyAppClientOriginRegistered :one
-- Whether any client app registered an origin: an authorization host that
-- serves authorize for client apps.
SELECT EXISTS (
    SELECT 1 FROM mod_users.app_client_origins
) AS registered;

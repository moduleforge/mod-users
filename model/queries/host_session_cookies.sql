-- Queries over mod_users.host_session_cookies: the SHA-256 digest of each host
-- session's cookie value. The raw value is never stored or passed to the
-- database.

-- name: CreateHostSessionCookie :one
-- cookie_hash is the 32-byte SHA-256 digest of the cookie value. MF101 when the
-- session is a child or an impersonation; a repeated digest violates
-- host_session_cookies_hash_uq (23505) and a second row for a session its
-- primary key.
INSERT INTO mod_users.host_session_cookies (session_id, cookie_hash)
VALUES ($1, $2)
RETURNING *;

-- name: GetLiveSessionByHostCookieHash :one
-- Resolves a host cookie digest to its host session only while that session is
-- unrevoked and unexpired; no row otherwise.
SELECT s.*
FROM mod_users.host_session_cookies c
JOIN mod_users.sessions s ON s.id = c.session_id
WHERE c.cookie_hash = $1
  AND s.revoked_at IS NULL
  AND s.expires_at > now();

-- name: GetHostSessionCookieBySession :one
SELECT * FROM mod_users.host_session_cookies WHERE session_id = $1;

-- name: DeleteHostSessionCookie :execrows
DELETE FROM mod_users.host_session_cookies WHERE session_id = $1;

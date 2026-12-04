-- Queries over mod_users.sessions, session_factors and session_refresh_tokens,
-- plus thin wrappers over the mod_users availability and liveness functions.

-- ---------------------------------------------------------------------------
-- Sessions
-- ---------------------------------------------------------------------------

-- name: CreateSession :one
-- impersonator_session_id, impersonated_profile_id, impersonator_profile_id and
-- impersonation_reason are all NULL or all set (sessions_impersonation_complete);
-- MF101 on nesting or an unheld profile.
INSERT INTO mod_users.sessions (
    principal_id, app_id, acr, amr, auth_time, expires_at,
    impersonator_session_id, impersonated_profile_id, impersonation_reason,
    impersonator_profile_id
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10
)
RETURNING *;

-- name: CreateDelegatedSession :one
-- A delegated child session of a host session: parent_session_id names the
-- parent and app_id is the client app. MF101 when the parent is missing,
-- revoked or expired, of another principal, itself a child or an
-- impersonation, when the app is null or the parent's, when acr is above the
-- parent's, or when expires_at is after the parent's.
-- In the same statement, before the insert, an unrevoked child of the same
-- (parent, app) whose expires_at has passed is revoked with the reason
-- 'expired': it holds the sessions_live_child_per_app_uq slot but is not live,
-- so the app opens again with a fresh child while the parent lives. A second
-- live child of the same (parent, app) still violates
-- sessions_live_child_per_app_uq (SQLSTATE 23505); the caller then reads the
-- live child with GetLiveChildSession. The insert's WHERE reads
-- expired_children so the revocation completes before the row is inserted.
WITH expired_children AS (
    UPDATE mod_users.sessions
    SET revoked_at = now(),
        revoke_reason = 'expired'
    WHERE parent_session_id = $7
      AND app_id = $2
      AND revoked_at IS NULL
      AND expires_at <= now()
    RETURNING id
)
INSERT INTO mod_users.sessions (
    principal_id, app_id, acr, amr, auth_time, expires_at, parent_session_id
)
SELECT $1, $2, $3, $4, $5, $6, $7
WHERE (SELECT count(*) FROM expired_children) >= 0
RETURNING *;

-- name: GetLiveChildSession :one
-- The live (unrevoked, unexpired) delegated child of a live parent for an app;
-- no row when there is none or when the parent is revoked or expired.
SELECT s.* FROM mod_users.sessions s
WHERE s.parent_session_id = @parent_session_id
  AND s.app_id = @app_id
  AND s.revoked_at IS NULL
  AND s.expires_at > now()
  AND EXISTS (
      SELECT 1 FROM mod_users.sessions parent
      WHERE parent.id = s.parent_session_id
        AND parent.revoked_at IS NULL
        AND parent.expires_at > now()
  );

-- name: ListLiveChildSessions :many
-- Every unrevoked delegated child of a parent.
SELECT * FROM mod_users.sessions
WHERE parent_session_id = $1 AND revoked_at IS NULL
ORDER BY id;

-- name: GetSessionByUUID :one
SELECT * FROM mod_users.sessions WHERE uuid = $1;

-- name: GetSessionByID :one
SELECT * FROM mod_users.sessions WHERE id = $1;

-- name: ListLiveSessionsByPrincipal :many
-- Unrevoked, unexpired sessions; a delegated child whose parent is revoked or
-- expired is not live (as in session_liveness) and is left out.
SELECT s.* FROM mod_users.sessions s
WHERE s.principal_id = $1
  AND s.revoked_at IS NULL
  AND s.expires_at > now()
  AND NOT EXISTS (
      SELECT 1 FROM mod_users.sessions parent
      WHERE parent.id = s.parent_session_id
        AND (parent.revoked_at IS NOT NULL OR parent.expires_at <= now())
  )
ORDER BY s.last_seen_at DESC, s.id DESC;

-- name: ListImpersonationChildren :many
SELECT * FROM mod_users.sessions
WHERE impersonator_session_id = $1 AND revoked_at IS NULL;

-- name: TouchSession :exec
UPDATE mod_users.sessions SET last_seen_at = now() WHERE id = $1;

-- name: UpdateSessionAssurance :one
-- After a step-up: the recomputed acr/amr and a fresh auth_time.
UPDATE mod_users.sessions
SET acr = $2,
    amr = $3,
    auth_time = $4
WHERE id = $1
RETURNING *;

-- name: SetSessionExpiry :one
-- Impersonation renew.
UPDATE mod_users.sessions SET expires_at = $2 WHERE id = $1 RETURNING *;

-- name: RevokeSession :one
-- Only an unrevoked session is revoked (no row otherwise).
UPDATE mod_users.sessions
SET revoked_at = now(),
    revoke_reason = $2
WHERE id = $1 AND revoked_at IS NULL
RETURNING *;

-- name: RevokeSessionsByPrincipal :many
-- Disable and "log out everywhere"; returns the revoked sessions.
UPDATE mod_users.sessions
SET revoked_at = now(),
    revoke_reason = $2
WHERE principal_id = $1 AND revoked_at IS NULL
RETURNING *;

-- name: RevokeImpersonationChildren :many
-- Ends the impersonation sessions started from a parent session.
UPDATE mod_users.sessions
SET revoked_at = now(),
    revoke_reason = $2
WHERE impersonator_session_id = $1 AND revoked_at IS NULL
RETURNING *;

-- name: RevokeDelegatedChildren :many
-- The revocation cascade: revokes the unrevoked delegated children of one
-- parent session in one statement and returns them. Children of any other
-- parent are untouched.
UPDATE mod_users.sessions
SET revoked_at = now(),
    revoke_reason = $2
WHERE parent_session_id = $1 AND revoked_at IS NULL
RETURNING *;

-- name: RevokeDirectSessionsOfApp :many
-- Ends the live direct (non-delegated) sessions of an app: the sessions that
-- carry the app and no parent session. An app that becomes a client app holds
-- only delegated sessions afterwards. Returns the revoked sessions; repeating
-- it revokes nothing.
UPDATE mod_users.sessions
SET revoked_at = now(),
    revoke_reason = $2
WHERE app_id = $1 AND parent_session_id IS NULL AND revoked_at IS NULL
RETURNING *;

-- name: RevokeSessionsImpersonatingProfile :many
-- A profile that ended: sessions impersonating it end with 'profile_ended'.
UPDATE mod_users.sessions
SET revoked_at = now(),
    revoke_reason = 'profile_ended'
WHERE impersonated_profile_id = $1 AND revoked_at IS NULL
RETURNING *;

-- ---------------------------------------------------------------------------
-- Session factors
-- ---------------------------------------------------------------------------

-- name: UpsertSessionFactor :one
-- Add a factor, or re-verify it (step-up). MF101 when the credential belongs to
-- another principal.
INSERT INTO mod_users.session_factors (session_id, credential_id, asserted_acr)
VALUES ($1, $2, $3)
ON CONFLICT (session_id, credential_id) DO UPDATE
SET verified_at = now(),
    asserted_acr = EXCLUDED.asserted_acr
RETURNING *;

-- name: ListSessionFactors :many
-- The factors with their credential and kind, for acr/amr derivation and the
-- session view.
SELECT sqlc.embed(f), c.kind, c.uuid AS credential_uuid, k.amr, k.factor, k.base_acr
FROM mod_users.session_factors f
JOIN mod_users.credentials c ON c.id = f.credential_id
JOIN mod_users.credential_kinds k ON k.kind = c.kind
WHERE f.session_id = $1
ORDER BY f.verified_at, f.credential_id;

-- name: ListSessionAMR :many
-- Distinct amr values of the session's unrevoked factors.
SELECT DISTINCT k.amr
FROM mod_users.session_factors f
JOIN mod_users.credentials c ON c.id = f.credential_id
JOIN mod_users.credential_kinds k ON k.kind = c.kind
WHERE f.session_id = $1 AND c.revoked_at IS NULL
ORDER BY k.amr;

-- name: CopySessionFactors :many
-- Copies every factor of a parent session to a child in one statement:
-- credential ids, asserted_acr and verified_at are copied as they are (not
-- reset to now), so the child's acr and auth time follow the parent's. Copies
-- nothing unless the child's parent_session_id is the source session. MF101
-- when a credential does not belong to the child's principal.
INSERT INTO mod_users.session_factors (session_id, credential_id, asserted_acr, verified_at)
SELECT @child_session_id::bigint, f.credential_id, f.asserted_acr, f.verified_at
FROM mod_users.session_factors f
WHERE f.session_id = @parent_session_id::bigint
  AND EXISTS (
      SELECT 1 FROM mod_users.sessions c
      WHERE c.id = @child_session_id::bigint
        AND c.parent_session_id = @parent_session_id::bigint
  )
RETURNING *;

-- ---------------------------------------------------------------------------
-- Refresh lineages
-- ---------------------------------------------------------------------------

-- name: CreateRefreshToken :one
-- A new token; lineage_uuid is supplied by the caller (a fresh uuid for a new
-- lineage or fork, the existing one for rotation).
INSERT INTO mod_users.session_refresh_tokens (session_id, lineage_uuid, token_hash, expires_at)
VALUES ($1, $2, $3, $4)
RETURNING *;

-- name: GetRefreshTokenByHash :one
-- Reuse lookup: a row with used_at set presented again is reuse.
SELECT * FROM mod_users.session_refresh_tokens WHERE token_hash = $1;

-- name: UseRefreshToken :one
-- Atomic rotation step: marks a live, unused token used. The caller reads the
-- token with GetRefreshTokenByHash first, so no row here means the token
-- expired after that read or a concurrent refresh used it first; the caller
-- tells the two apart from the row it already holds.
UPDATE mod_users.session_refresh_tokens
SET used_at = now()
WHERE token_hash = $1
  AND used_at IS NULL
  AND expires_at > now()
RETURNING *;

-- name: SetRefreshTokenReplacedBy :exec
UPDATE mod_users.session_refresh_tokens
SET replaced_by_id = $2
WHERE id = $1 AND used_at IS NOT NULL;

-- name: ListRefreshTokensByLineage :many
SELECT * FROM mod_users.session_refresh_tokens
WHERE lineage_uuid = $1
ORDER BY id;

-- name: ExpireRefreshTokensBySession :execrows
-- Session revocation: the session's live tokens stop rotating.
UPDATE mod_users.session_refresh_tokens
SET expires_at = now()
WHERE session_id = $1 AND used_at IS NULL AND expires_at > now();

-- name: DeleteExpiredRefreshTokens :execrows
DELETE FROM mod_users.session_refresh_tokens WHERE expires_at < $1;

-- ---------------------------------------------------------------------------
-- Availability, liveness and acr wrappers
-- ---------------------------------------------------------------------------

-- name: ProfileAvailability :one
-- 'available' or a lock reason (not_held, inactive, principal_disabled,
-- confined, credential_not_authorized, provider_required, acr_too_low).
SELECT mod_users.profile_availability(@session_id::bigint, @profile_id::bigint)::text AS availability;

-- name: ProfileGate :one
-- ProfileAvailability without the profile's status check: 'available' or the
-- first failing gate reason (not_held, principal_disabled, confined,
-- credential_not_authorized, provider_required, acr_too_low), whatever the
-- profile's status. For a profile that is not active, which ProfileAvailability
-- reports as inactive before the party gate is reached.
SELECT mod_users.profile_gate(@session_id::bigint, @profile_id::bigint)::text AS availability;

-- name: ProfileAvailabilityExcluding :one
-- ProfileAvailability evaluated as if the session did not hold the credential
-- (its factor and its contribution to the acr left out): whether the session
-- satisfies the profile's party gate through another factor.
SELECT mod_users.profile_availability_excluding(
    @session_id::bigint, @profile_id::bigint, @exclude_credential_id::bigint
)::text AS availability;

-- name: CredentialProfileAvailability :one
-- Returns the availability status, one of (in this order):
--   1. 'available'                   the profile is derivable from the credential;
--   2. 'credential_revoked'          revoked_at is set (reported first);
--   3. 'credential_expired'          expires_at <= now();
--   4. a ProfileAvailability reason: 'not_held', 'inactive',
--      'principal_disabled', 'confined', 'credential_not_authorized',
--      'provider_required', or 'acr_too_low';
--   5. 'not_held' for an unknown credential.
SELECT mod_users.credential_profile_availability(@credential_id::bigint, @profile_id::bigint)::text AS availability;

-- name: SessionLiveness :one
-- The per-request check for an interactive token; always one row.
SELECT session_id, principal_id, profile_id, party_id, impersonator_principal_id,
       app_id, acr, amr::text[] AS amr, auth_time, status
FROM mod_users.session_liveness(
    @session_uuid::uuid, @principal_uuid::uuid, @profile_uuid::uuid
);

-- name: CredentialLiveness :one
-- The per-request check for a client-credentials token; always one row.
SELECT * FROM mod_users.credential_liveness(
    @credential_uuid::uuid, @principal_uuid::uuid, @profile_uuid::uuid
);

-- name: SessionACR :one
-- NULL when the session has no unrevoked factor (an impersonation session
-- carries its parent's acr).
SELECT mod_users.session_acr(@session_id::bigint)::smallint AS acr;

package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	coredb "github.com/moduleforge/core-model/db"
	"github.com/moduleforge/mod-users/api/internal/config"
	usersdb "github.com/moduleforge/mod-users/model/db"
)

// ClientOrigin is a registered browser origin of a client app.
type ClientOrigin struct {
	AppID     int64
	AppSlug   string
	Origin    string
	CreatedAt time.Time
}

// AppClientOriginService maintains the client-origin registry
// (mod_users.app_client_origins): the browser origins of each client app an
// authorization host delegates sessions to. The registered origins are the
// only redirect targets of POST /v1/session/authorize and the host's CORS
// allow-list for client apps.
//
// It has no HTTP route: the host's deployer (MFManager) writes the registry
// in-process, in its own transaction, when it deploys or removes a client app.
// The methods are trusted: they authorize nothing and write no observation, so
// only deployment code may call them. An app's role cannot write mod_users, so
// a client app never calls them.
type AppClientOriginService struct{}

// NewAppClientOriginService constructs an AppClientOriginService. It holds no
// state; every method runs on the caller's transaction.
func NewAppClientOriginService() *AppClientOriginService { return &AppClientOriginService{} }

// ErrClientOriginInvalid is the invalid-input error of an origin that is not a
// bare https origin (http only for localhost, a *.localhost name or 127.0.0.1).
var ErrClientOriginInvalid = invalidField("origin", "users.client_origin_invalid",
	"origin must be a bare https origin (http only for localhost, *.localhost or 127.0.0.1)")

// ErrClientAppUnknown is the invalid-input error of an app slug that names no
// app (or, for a registration, an archived app).
var ErrClientAppUnknown = invalidField("app", "users.app_unknown", "unknown app")

// RegisterOriginInTx registers origin for the client app appSlug in the
// caller's transaction and returns the registration. origin is validated with
// the CORS_ORIGINS origin parser and the registry's schema format and stored
// normalized (lowercase, no trailing slash). Registering an origin the app
// already has is a no-op that returns the existing row. A new registration
// revokes the app's live direct (non-delegated) sessions with the reason
// admin, in the same transaction. An unknown or archived
// app is ErrClientAppUnknown; an invalid origin is ErrClientOriginInvalid.
func (s *AppClientOriginService) RegisterOriginInTx(ctx context.Context, tx pgx.Tx, appSlug, origin string) (ClientOrigin, error) {
	normalized, problem := config.ParseClientOrigin(origin)
	if problem != "" {
		return ClientOrigin{}, ErrClientOriginInvalid
	}
	app, err := clientApp(ctx, tx, appSlug)
	if err != nil {
		return ClientOrigin{}, err
	}
	if app.ArchivedAt != nil {
		return ClientOrigin{}, ErrClientAppUnknown
	}

	// The insert runs in a savepoint so a duplicate does not abort the
	// caller's transaction.
	sp, err := tx.Begin(ctx)
	if err != nil {
		return ClientOrigin{}, fmt.Errorf("client origins: begin savepoint: %w", err)
	}
	defer func() { _ = sp.Rollback(ctx) }()
	row, err := usersdb.New(sp).CreateAppClientOrigin(ctx, usersdb.CreateAppClientOriginParams{
		AppID: app.ID, Origin: normalized,
	})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == uniqueViolationSQLState {
			if rbErr := sp.Rollback(ctx); rbErr != nil {
				return ClientOrigin{}, fmt.Errorf("client origins: roll back savepoint: %w", rbErr)
			}
			return existingOrigin(ctx, tx, app, normalized)
		}
		if errors.As(err, &pgErr) && pgErr.Code == checkViolationSQLState {
			return ClientOrigin{}, ErrClientOriginInvalid
		}
		return ClientOrigin{}, fmt.Errorf("client origins: register: %w", err)
	}
	if err := sp.Commit(ctx); err != nil {
		return ClientOrigin{}, fmt.Errorf("client origins: release savepoint: %w", err)
	}
	// An app with a registered origin is a client app and signs in only through
	// delegation: end its direct sessions in this transaction so every session
	// carrying its audience is a delegated child of a host session.
	if _, err := usersdb.New(tx).RevokeDirectSessionsOfApp(ctx, usersdb.RevokeDirectSessionsOfAppParams{
		AppID: pgtype.Int8{Int64: app.ID, Valid: true}, RevokeReason: pgtype.Text{String: SessionRevokeAdmin, Valid: true},
	}); err != nil {
		return ClientOrigin{}, fmt.Errorf("client origins: end direct sessions: %w", err)
	}
	return toClientOrigin(row, app.Slug), nil
}

// RemoveOriginInTx removes the registration of origin for the client app
// appSlug in the caller's transaction and reports whether one existed. origin
// is normalized as RegisterOriginInTx does. Removing the last origin of an
// app makes authorize refuse the app. An unknown app is ErrClientAppUnknown;
// an archived app's origins can still be removed.
func (s *AppClientOriginService) RemoveOriginInTx(ctx context.Context, tx pgx.Tx, appSlug, origin string) (bool, error) {
	normalized, problem := config.ParseClientOrigin(origin)
	if problem != "" {
		return false, ErrClientOriginInvalid
	}
	app, err := clientApp(ctx, tx, appSlug)
	if err != nil {
		return false, err
	}
	n, err := usersdb.New(tx).DeleteAppClientOrigin(ctx, usersdb.DeleteAppClientOriginParams{
		AppID: app.ID, Origin: normalized,
	})
	if err != nil {
		return false, fmt.Errorf("client origins: remove: %w", err)
	}
	return n > 0, nil
}

// ListOriginsInTx returns the registered origins of the client app appSlug,
// ordered by origin, in the caller's transaction. An unknown app is
// ErrClientAppUnknown.
func (s *AppClientOriginService) ListOriginsInTx(ctx context.Context, tx pgx.Tx, appSlug string) ([]ClientOrigin, error) {
	app, err := clientApp(ctx, tx, appSlug)
	if err != nil {
		return nil, err
	}
	rows, err := usersdb.New(tx).ListAppClientOrigins(ctx, app.ID)
	if err != nil {
		return nil, fmt.Errorf("client origins: list: %w", err)
	}
	out := make([]ClientOrigin, len(rows))
	for i, r := range rows {
		out[i] = toClientOrigin(r, app.Slug)
	}
	return out, nil
}

// checkViolationSQLState is the standard Postgres code for a CHECK violation.
const checkViolationSQLState = "23514"

func clientApp(ctx context.Context, tx pgx.Tx, slug string) (coredb.GetAppBySlugRow, error) {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return coredb.GetAppBySlugRow{}, ErrClientAppUnknown
	}
	app, err := coredb.New(tx).GetAppBySlug(ctx, slug)
	if errors.Is(err, pgx.ErrNoRows) {
		return coredb.GetAppBySlugRow{}, ErrClientAppUnknown
	}
	if err != nil {
		return coredb.GetAppBySlugRow{}, fmt.Errorf("client origins: resolve app: %w", err)
	}
	return app, nil
}

func existingOrigin(ctx context.Context, tx pgx.Tx, app coredb.GetAppBySlugRow, origin string) (ClientOrigin, error) {
	row, err := usersdb.New(tx).GetAppClientOriginBySlug(ctx, usersdb.GetAppClientOriginBySlugParams{
		AppSlug: app.Slug, Origin: origin,
	})
	if err != nil {
		return ClientOrigin{}, fmt.Errorf("client origins: read registration: %w", err)
	}
	return toClientOrigin(row, app.Slug), nil
}

func toClientOrigin(r usersdb.AppClientOrigin, slug string) ClientOrigin {
	return ClientOrigin{AppID: r.AppID, AppSlug: slug, Origin: r.Origin, CreatedAt: r.CreatedAt.Time.UTC()}
}

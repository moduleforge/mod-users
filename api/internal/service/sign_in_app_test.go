package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/moduleforge/core-api/apiresp"
	coredb "github.com/moduleforge/core-model/db"
	usersdb "github.com/moduleforge/mod-users/model/db"
)

// signInAppUsersQ answers ListAppClientOrigins from origins; every other
// method panics through the nil embedded interface, so a sign-in that reaches
// credential work after a refusal fails the test.
type signInAppUsersQ struct {
	usersdb.Querier
	origins map[int64][]usersdb.AppClientOrigin
}

func (f *signInAppUsersQ) ListAppClientOrigins(_ context.Context, appID int64) ([]usersdb.AppClientOrigin, error) {
	return f.origins[appID], nil
}

// signInAppCoreQ answers GetAppBySlug from apps.
type signInAppCoreQ struct {
	coredb.Querier
	apps map[string]coredb.GetAppBySlugRow
}

func (f *signInAppCoreQ) GetAppBySlug(_ context.Context, slug string) (coredb.GetAppBySlugRow, error) {
	app, ok := f.apps[slug]
	if !ok {
		return coredb.GetAppBySlugRow{}, pgx.ErrNoRows
	}
	return app, nil
}

const (
	signInHostAppID     = 1
	signInClientAppID   = 2
	signInArchivedAppID = 3
)

func newSignInAppService() *SessionService {
	archived := time.Unix(1000, 0)
	return &SessionService{
		q: &signInAppUsersQ{origins: map[int64][]usersdb.AppClientOrigin{
			signInClientAppID:   {{AppID: signInClientAppID, Origin: "https://client.test"}},
			signInArchivedAppID: {{AppID: signInArchivedAppID, Origin: "https://old.test"}},
		}},
		coreQ: &signInAppCoreQ{apps: map[string]coredb.GetAppBySlugRow{
			"host":     {ID: signInHostAppID, Slug: "host"},
			"client":   {ID: signInClientAppID, Slug: "client"},
			"archived": {ID: signInArchivedAppID, Slug: "archived", ArchivedAt: &archived},
		}},
	}
}

func assertAppUnknown(t *testing.T, name string, err error) {
	t.Helper()
	if !errors.Is(err, apiresp.ErrInvalidInput) || errors.Is(err, ErrDirectSignInNotAllowed) {
		t.Errorf("%s: got %v, want invalid input users.app_unknown", name, err)
	}
}

func TestResolveSignInApp(t *testing.T) {
	t.Parallel()
	s := newSignInAppService()
	ctx := context.Background()

	if id, err := s.ResolveSignInApp(ctx, "  "); err != nil || id != 0 {
		t.Errorf("no app: got (%d, %v), want (0, nil)", id, err)
	}
	if id, err := s.ResolveSignInApp(ctx, "host"); err != nil || id != signInHostAppID {
		t.Errorf("app with no registered origin: got (%d, %v), want (%d, nil)", id, err, signInHostAppID)
	}
	if _, err := s.ResolveSignInApp(ctx, "client"); !errors.Is(err, ErrDirectSignInNotAllowed) {
		t.Errorf("registered client app: got %v, want ErrDirectSignInNotAllowed", err)
	}
	_, err := s.ResolveSignInApp(ctx, "nope")
	assertAppUnknown(t, "unknown app", err)
	_, err = s.ResolveSignInApp(ctx, "archived")
	assertAppUnknown(t, "archived app", err)
}

func TestDirectSignInNotAllowedShape(t *testing.T) {
	t.Parallel()
	e := ErrDirectSignInNotAllowed
	if e.Status != 403 || e.Code != "forbidden" {
		t.Fatalf("status/code = %d/%s, want 403/forbidden", e.Status, e.Code)
	}
	if len(e.Details) != 1 || e.Details[0].Code != CodeDirectSignInNotAllowed || e.Details[0].Field != "app" {
		t.Fatalf("details = %+v, want one app detail %s", e.Details, CodeDirectSignInNotAllowed)
	}
	if CodeDirectSignInNotAllowed != "users.direct_sign_in_not_allowed" {
		t.Fatalf("code = %s", CodeDirectSignInNotAllowed)
	}
}

// Every direct sign-in naming a registered client app is refused before any
// credential lookup: the fakes panic on any query other than the app lookups.
func TestDirectSignInRefusesClientAppBeforeCredentialWork(t *testing.T) {
	t.Parallel()
	s := newSignInAppService()
	ctx := context.Background()
	for name, call := range map[string]func() error{
		"password": func() error {
			_, err := s.LoginWithPassword(ctx, LoginInput{Email: "a@example.com", Password: "pw", AppSlug: "client"})
			return err
		},
		"email code": func() error {
			_, err := s.LoginWithEmailCode(ctx, LoginInput{Email: "a@example.com", Code: "123456", AppSlug: "client"})
			return err
		},
		"device token": func() error {
			_, err := s.LoginWithDeviceToken(ctx, "device", "token", "client")
			return err
		},
	} {
		if err := call(); !errors.Is(err, ErrDirectSignInNotAllowed) {
			t.Errorf("%s: got %v, want ErrDirectSignInNotAllowed", name, err)
		}
	}
}

// createSessionRow refuses a registered client app before any write or
// principal lookup (the transaction here is nil).
func TestCreateSessionRowRefusesClientApp(t *testing.T) {
	t.Parallel()
	s := newSignInAppService()
	_, err := s.createSessionRow(context.Background(), nil, s.q, StartSessionInput{
		PrincipalID: 9, AppID: signInClientAppID, Factors: []Factor{{CredentialID: 1}},
	})
	if !errors.Is(err, ErrDirectSignInNotAllowed) {
		t.Fatalf("got %v, want ErrDirectSignInNotAllowed", err)
	}
}

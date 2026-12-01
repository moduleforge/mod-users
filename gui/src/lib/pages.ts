// A router-agnostic table of the standard pages, so an app maps them onto its
// router in one place. Each entry is a path, the component to mount there and
// the kind of page it is; the app supplies each component's props (callbacks,
// parsed query values) when it renders the entry.

import type { ComponentType } from 'react';
import { USERS_GUI_ROUTES } from './routes';
import { AuthPage } from '../components/auth-page';
import { AuthCallbackPage } from '../components/auth-callback-page';
import { AuthorizePage } from '../components/authorize-page';
import { BootstrapPage } from '../components/bootstrap-page';
import { CredentialsPanel } from '../components/credentials-panel';
import { EmailCodePage } from '../components/email-code-page';
import { ForgotPasswordPage } from '../components/forgot-password-page';
import { IdentifiersPanel } from '../components/identifiers-panel';
import { InvitationsView } from '../components/invitations-view';
import { OidcCallbackPage } from '../components/oidc-callback-page';
import { OidcConfigPage } from '../components/oidc-config-page';
import { ResetPasswordPage } from '../components/reset-password-page';
import { SelectProfilePage } from '../components/select-profile-page';
import { SessionsPanel } from '../components/sessions-panel';
import { VerifyEmailPage } from '../components/verify-email-page';

/**
 * What a page needs from the app:
 *
 * - `public`: reachable signed out (sign-in, recovery, first-run setup and the
 *   OIDC return).
 * - `authenticated`: mount inside `RequireAuth`.
 * - `host`: only a deployment that is an authorization host mounts it
 *   (`AuthorizePage`).
 * - `client`: only an app that signs in through an authorization host mounts it
 *   (`AuthCallbackPage`).
 */
export type UsersGuiPageKind = 'public' | 'authenticated' | 'host' | 'client';

export interface UsersGuiPage {
  /** A value of `USERS_GUI_ROUTES`. */
  path: string;
  /**
   * The page component. Its props differ per page (see the README's component
   * table), so the entry is typed loosely and the app passes the props.
   */
  Component: ComponentType<any>;
  kind: UsersGuiPageKind;
}

/**
 * The standard pages, one entry per route that has a page component. The
 * `account` home route has no library page and is not listed. The table holds
 * no state; each call returns a fresh array.
 */
export function usersGuiPages(): UsersGuiPage[] {
  return [
    { path: USERS_GUI_ROUTES.login, Component: AuthPage, kind: 'public' },
    { path: USERS_GUI_ROUTES.oidcReturn, Component: OidcCallbackPage, kind: 'public' },
    { path: USERS_GUI_ROUTES.forgotPassword, Component: ForgotPasswordPage, kind: 'public' },
    { path: USERS_GUI_ROUTES.resetPassword, Component: ResetPasswordPage, kind: 'public' },
    { path: USERS_GUI_ROUTES.emailCode, Component: EmailCodePage, kind: 'public' },
    { path: USERS_GUI_ROUTES.verifyEmail, Component: VerifyEmailPage, kind: 'authenticated' },
    { path: USERS_GUI_ROUTES.oidcConfig, Component: OidcConfigPage, kind: 'public' },
    { path: USERS_GUI_ROUTES.selectProfile, Component: SelectProfilePage, kind: 'authenticated' },
    { path: USERS_GUI_ROUTES.invitations, Component: InvitationsView, kind: 'authenticated' },
    { path: USERS_GUI_ROUTES.accountCredentials, Component: CredentialsPanel, kind: 'authenticated' },
    { path: USERS_GUI_ROUTES.accountIdentifiers, Component: IdentifiersPanel, kind: 'authenticated' },
    { path: USERS_GUI_ROUTES.accountSessions, Component: SessionsPanel, kind: 'authenticated' },
    { path: USERS_GUI_ROUTES.bootstrap, Component: BootstrapPage, kind: 'public' },
    { path: USERS_GUI_ROUTES.authorize, Component: AuthorizePage, kind: 'host' },
    { path: USERS_GUI_ROUTES.authCallback, Component: AuthCallbackPage, kind: 'client' },
  ];
}

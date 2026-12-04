'use client';

import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@moduleforge/core-gui';
import { ErrorMessage } from './error-message';
import { LoginForm } from './login-form';
import { StepUpDialog } from './step-up-dialog';
import { useAuth } from '../lib/auth-context';
import {
  api,
  ApiRequestError,
  type AuthorizeConfirmation,
  type AuthorizeRequest,
} from '../lib/api';
import { parseAuthorizeQuery, type AuthorizeQuery } from '../lib/authorize-request';
import {
  GENERIC_FAILURE,
  STEP_UP_DECLINED_NOTICE,
  hasErrorCode,
  isStepUpDeclined,
  isWebUrl,
} from '../lib/self-service';
import { APP_LOGIN_NOT_GRANTED_COPY } from '../lib/sign-in';

export interface AuthorizePageProps {
  /**
   * The parsed query of the authorize URL: `client_id`, `code_challenge`,
   * `code_challenge_method` and `state`. The page reads no router; the app
   * passes the values its router parsed (for example
   * `Object.fromEntries(new URLSearchParams(location.search))`).
   */
  query: AuthorizeQuery;
  /** Called when the user declines the account confirmation. Nothing is sent to the client app. */
  onCancel?: () => void;
}

type Phase =
  | { kind: 'waiting' }
  | { kind: 'authorizing' }
  | { kind: 'login' }
  | { kind: 'confirm'; confirmation: AuthorizeConfirmation }
  | { kind: 'redirecting' }
  | { kind: 'cancelled' }
  | { kind: 'error'; message: string; retryable: boolean };

const APP_LOGIN_NOT_GRANTED = 'users.app_login_not_granted';
const INVALID_REQUEST = 'This sign-in link is not valid. Return to the application and try again.';

/** Readable copy for a refused authorize call, and whether retrying could help. */
function describeAuthorizeError(err: unknown): { message: string; retryable: boolean } {
  if (isStepUpDeclined(err)) return { message: STEP_UP_DECLINED_NOTICE, retryable: true };
  if (!(err instanceof ApiRequestError)) {
    console.error('[authorize]', err);
    return { message: GENERIC_FAILURE, retryable: false };
  }
  if (hasErrorCode(err, 'users.client_not_registered')) {
    return {
      message: 'This application is not set up to sign in here.',
      retryable: false,
    };
  }
  if (hasErrorCode(err, APP_LOGIN_NOT_GRANTED)) {
    return {
      message: APP_LOGIN_NOT_GRANTED_COPY,
      retryable: false,
    };
  }
  if (hasErrorCode(err, 'users.delegation_not_allowed')) {
    return {
      message:
        'This session cannot be used to sign in to another application. End any impersonation, sign in with your own account, and try again.',
      retryable: false,
    };
  }
  if (err.status === 403) {
    return { message: 'This sign-in request was refused.', retryable: false };
  }
  if (err.status === 400) return { message: INVALID_REQUEST, retryable: false };
  return { message: err.message, retryable: err.status === 0 || err.status >= 500 };
}

/** The account line of the confirmation prompt: the email, else the profile name. */
function accountLabel(confirmation: AuthorizeConfirmation): string {
  return (
    confirmation.account.email ??
    confirmation.account.profile?.display_name ??
    'your account'
  );
}

/**
 * The profile the client app's session will act as, shown beside the email;
 * null when the account has no email (the profile name is then the account
 * line) or no profile is available to act as.
 */
function actingProfileLabel(confirmation: AuthorizeConfirmation): string | null {
  const { email, profile } = confirmation.account;
  return email != null && profile != null ? profile.display_name : null;
}

/**
 * The authorization host's sign-in page for client apps, mounted at
 * `USERS_GUI_ROUTES.authorize` on the host's own origin. It validates the
 * query, then obtains the host session in order: this tab's own token; a
 * sibling host tab through the fork (`AuthProvider` runs it on mount); the
 * host cookie (the authorize call is a same-origin request and carries no
 * bearer when the tab holds none); otherwise `LoginForm`, continuing after
 * sign-in. It calls `POST /v1/session/authorize` and navigates the tab to the
 * `redirect_url` the host answers, never to a URL the query supplied.
 *
 * When the host resolves the session from the cookie it first answers a
 * confirmation request; the page shows "Continue as <account> (<profile>) to
 * <app>", naming the profile the client app's session will act as, and
 * re-posts with `confirm: true` only after the user agrees.
 *
 * Mounts its own `StepUpDialog`: an authorize call that needs a step-up
 * prompts through it. Do not mount another one on the same page. Needs
 * `AuthProvider`.
 */
export function AuthorizePage({ query, onCancel }: AuthorizePageProps) {
  const { isLoading } = useAuth();
  const { client_id, code_challenge, code_challenge_method, state } = query;
  const request = useMemo<AuthorizeRequest | null>(
    () => parseAuthorizeQuery({ client_id, code_challenge, code_challenge_method, state }),
    [client_id, code_challenge, code_challenge_method, state],
  );
  const [phase, setPhase] = useState<Phase>({ kind: 'waiting' });
  // One authorize call at a time, and none re-run by an effect re-fire: every
  // call counts toward the host's per-session rate limit.
  const busy = useRef(false);
  const started = useRef(false);

  const authorize = useCallback(
    async (confirm: boolean) => {
      if (request === null || busy.current) return;
      busy.current = true;
      setPhase({ kind: 'authorizing' });
      try {
        const response = await api.session.authorize(
          confirm ? { ...request, confirm: true } : request,
        );
        if ('redirect_url' in response) {
          // Only the host's own answer is ever navigated to. The host builds it
          // from the client app's registered origin; the scheme check keeps a
          // malformed answer from reaching the navigation as `javascript:`.
          const target: unknown = response.redirect_url;
          if (typeof target !== 'string' || !isWebUrl(target)) {
            setPhase({ kind: 'error', message: GENERIC_FAILURE, retryable: false });
            return;
          }
          setPhase({ kind: 'redirecting' });
          window.location.assign(target);
        } else if (!confirm && response.confirmation_required === true) {
          setPhase({ kind: 'confirm', confirmation: response });
        } else {
          // A second confirmation request, or an answer of no known shape:
          // never loop on the host.
          setPhase({ kind: 'error', message: GENERIC_FAILURE, retryable: false });
        }
      } catch (err) {
        if (err instanceof ApiRequestError && err.status === 401) {
          // No live host session: sign in here, then authorize again.
          setPhase({ kind: 'login' });
        } else {
          setPhase({ kind: 'error', ...describeAuthorizeError(err) });
        }
      } finally {
        busy.current = false;
      }
    },
    [request],
  );

  // Start once the tab's session settled (the provider's mount-time restore,
  // including the sibling fork, has finished).
  useEffect(() => {
    if (request === null || isLoading || started.current) return;
    started.current = true;
    void authorize(false);
  }, [request, isLoading, authorize]);

  let body: React.ReactNode;
  if (request === null) {
    body = <ErrorMessage message={INVALID_REQUEST} />;
  } else {
    switch (phase.kind) {
      case 'login':
        body = (
          <>
            <p className="mb-4 text-sm text-muted-foreground">
              Sign in to continue to your application.
            </p>
            {/* A sign-in with no landing profile leaves no access token; the
                host cookie the sign-in set still resolves the session. */}
            <LoginForm
              onSuccess={() => void authorize(false)}
              onSelectionRequired={() => void authorize(false)}
            />
          </>
        );
        break;
      case 'confirm':
        body = (
          <>
            <p className="text-sm">
              Continue as <strong>{accountLabel(phase.confirmation)}</strong>
              {actingProfileLabel(phase.confirmation) != null && (
                <>
                  {' '}
                  (<strong>{actingProfileLabel(phase.confirmation)}</strong>)
                </>
              )}{' '}
              to{' '}
              <strong>{phase.confirmation.client_app.name}</strong>?
            </p>
            <div className="mt-4 flex flex-wrap gap-2">
              <Button type="button" onClick={() => void authorize(true)}>
                Continue
              </Button>
              <Button
                type="button"
                variant="outline"
                onClick={() => {
                  setPhase({ kind: 'cancelled' });
                  onCancel?.();
                }}
              >
                Cancel
              </Button>
            </div>
          </>
        );
        break;
      case 'error':
        body = (
          <>
            <ErrorMessage message={phase.message} />
            {phase.retryable && (
              <Button type="button" variant="outline" onClick={() => void authorize(false)}>
                Try again
              </Button>
            )}
          </>
        );
        break;
      case 'cancelled':
        body = <p className="text-sm">Sign-in cancelled. You can close this page.</p>;
        break;
      case 'redirecting':
        body = <p className="text-sm">Returning you to the application...</p>;
        break;
      default:
        body = <p className="text-sm text-muted-foreground">One moment...</p>;
    }
  }

  return (
    <div className="flex min-h-full items-center justify-center p-6">
      <Card className="w-full max-w-sm">
        <CardHeader>
          <CardTitle>Sign in</CardTitle>
          <CardDescription>Continue to your application.</CardDescription>
        </CardHeader>
        <CardContent>{body}</CardContent>
      </Card>
      <StepUpDialog />
    </div>
  );
}

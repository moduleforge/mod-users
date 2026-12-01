'use client';

import { useEffect, useRef, useState } from 'react';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@moduleforge/core-gui';
import { useAuth } from '../lib/auth-context';
import { ApiRequestError, USERS_ERROR_CODES } from '../lib/api';
import {
  clearStoredHandoffVerifier,
  clearStoredSignIn,
  getStoredRefreshToken,
  getStoredSignInReturnPath,
  getStoredSignInState,
  getStoredToken,
} from '../lib/config';
import { isSafeReturnPath } from '../lib/return-path';
import { finishSignIn } from '../lib/sign-in';

export interface AuthCallbackPageProps {
  /**
   * Called once the sign-in completed, with the site-relative path the app
   * navigates to: the safe return path this tab stored when it started the
   * sign-in, else `defaultReturnPath`. When the sign-in ended with no landing
   * profile and `onSelectionRequired` is not supplied, this receives the
   * profile-selection route (`USERS_GUI_ROUTES.selectProfile`) instead. It is
   * also called, with `defaultReturnPath`, when the page is loaded again in a
   * tab that already holds a session.
   */
  onComplete: (returnPath: string) => void;
  /**
   * Called when the sign-in failed: a `state` that is missing or does not
   * match this tab's, a missing code, a sign-in this tab did not start, or a
   * refused redemption. `message` is readable and safe to display directly.
   */
  onError: (message: string) => void;
  /**
   * Called instead of `onComplete` when the sign-in succeeded but found no
   * landing profile (`selection_required`): the app navigates to
   * `selectProfilePath` and resumes at `returnPath` after the choice.
   */
  onSelectionRequired?: (selectProfilePath: string, returnPath: string) => void;
  /** Fallback return path when no safe stored path exists. Defaults to `'/'`. */
  defaultReturnPath?: string;
}

const STATE_ERROR =
  'This sign-in could not be verified. Please start again from the sign-in page.';
const CODE_MISSING_ERROR = 'Sign-in did not complete. Please start again from the sign-in page.';
const VERIFIER_MISSING_ERROR =
  'Sign-in must be completed in the same browser tab where it was started. Please start again from the sign-in page.';
const REDEEM_ERROR = 'Sign-in failed: your session could not be established. Please try again.';

/**
 * The client app's landing page for the remote sign-in, mounted at
 * `USERS_GUI_ROUTES.authCallback`. The host redirects here with
 * `#code=<one-time code>&state=<state>` in the URL fragment. The page scrubs
 * the fragment, checks `state` against the value this tab stored when it
 * started the sign-in, redeems the code once with this tab's PKCE verifier
 * (`POST {host}/v1/auth/handoff`), and keeps the tokens in this tab's
 * sessionStorage only. Needs `AuthProvider`.
 */
export function AuthCallbackPage({
  onComplete,
  onError,
  onSelectionRequired,
  defaultReturnPath = '/',
}: AuthCallbackPageProps) {
  const { completeHandoff } = useAuth();
  const [message, setMessage] = useState<string>('Signing you in...');
  // The code is single-use and the fragment is gone after the first run, so a
  // re-run of the effect (StrictMode, a changed callback prop) must not start
  // a second attempt.
  const hasProcessed = useRef(false);

  useEffect(() => {
    if (hasProcessed.current) return;
    hasProcessed.current = true;

    function fail(text: string) {
      // Shown here as well as reported, so an app that does not navigate away
      // on `onError` does not leave "Signing you in..." up forever.
      setMessage(text);
      onError(text);
    }

    async function run() {
      const rawHash = window.location.hash.startsWith('#')
        ? window.location.hash.slice(1)
        : window.location.hash;
      const params = new URLSearchParams(rawHash);
      const code = params.get('code');
      const returnedState = params.get('state');

      // Scrub before anything can run or throw: the code must not linger in
      // history or be re-read by a remount. `replaceState` adds no history
      // entry.
      try {
        window.history.replaceState(null, '', window.location.pathname + window.location.search);
      } catch {
        // The history API may be unavailable (test environments); ignore.
      }

      if (code === null && returnedState === null) {
        // Loaded with no fragment: the page was reloaded after the redemption
        // (the fragment was scrubbed), or opened directly. A tab that already
        // holds a session just continues; nothing is redeemed or cleared.
        if (getStoredToken() !== null || getStoredRefreshToken() !== null) {
          onComplete(defaultReturnPath);
        } else {
          fail(CODE_MISSING_ERROR);
        }
        return;
      }

      const storedState = getStoredSignInState();
      if (storedState === null || returnedState === null || returnedState !== storedState) {
        // A callback this tab did not start (or a forged one): refuse, and
        // drop the pending attempt so its verifier cannot be paired with the
        // unverified code.
        clearStoredHandoffVerifier();
        clearStoredSignIn();
        fail(STATE_ERROR);
        return;
      }
      if (code === null || code === '') {
        clearStoredHandoffVerifier();
        clearStoredSignIn();
        fail(CODE_MISSING_ERROR);
        return;
      }

      // Read the return path before the stored sign-in is cleared. It is
      // sessionStorage, writable by anything in the page, so validate it.
      const storedReturn = getStoredSignInReturnPath();
      const returnPath = isSafeReturnPath(storedReturn) ? storedReturn : defaultReturnPath;

      let response;
      try {
        // Redeems at the host with this tab's verifier and clears the
        // verifier whatever the outcome: a failed verifier check consumes the
        // code on the host, so the attempt cannot be retried.
        response = await completeHandoff(code);
      } catch (err) {
        clearStoredHandoffVerifier();
        clearStoredSignIn();
        if (
          err instanceof ApiRequestError &&
          err.code === USERS_ERROR_CODES.handoffVerifierMissing
        ) {
          fail(VERIFIER_MISSING_ERROR);
        } else {
          console.error('[auth-callback] completeHandoff failed', err);
          fail(REDEEM_ERROR);
        }
        return;
      }

      clearStoredHandoffVerifier();
      clearStoredSignIn();
      finishSignIn(response, returnPath, {
        onSuccess: (path) => onComplete(path ?? defaultReturnPath),
        onSelectionRequired: onSelectionRequired
          ? (selectPath, resumePath) =>
              onSelectionRequired(selectPath, resumePath ?? defaultReturnPath)
          : undefined,
      });
    }

    void run();
  }, [completeHandoff, defaultReturnPath, onComplete, onError, onSelectionRequired]);

  return (
    <div className="flex min-h-full items-center justify-center p-6">
      <Card className="w-full max-w-sm">
        <CardHeader>
          <CardTitle>Signing you in</CardTitle>
          <CardDescription>{message}</CardDescription>
        </CardHeader>
        <CardContent>
          <p className="text-sm text-muted-foreground">
            One moment while we finish setting up your session.
          </p>
        </CardContent>
      </Card>
    </div>
  );
}

'use client';

import React, {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react';
import {
  api,
  ApiActionRequiredError,
  ApiRequestError,
  readPendingSelectionProfiles,
  setStepUpHandler,
  subscribeSessionEvents,
  USERS_ERROR_CODES,
  type LockRemedy,
  type LoginOptions,
  type ProfileView,
  type SessionEvent,
  type SessionInfo,
  type SessionView,
  type StepUpHandler,
  type TokenResponse,
  type UserView,
} from './api';
import { discoverAuthHost, getCachedAuthHost } from './auth-host';
import {
  clearStoredSession,
  clearStoredToken,
  DEFAULT_UNAUTHENTICATED_REDIRECT_URL,
  getStoredImpersonating,
  getStoredRefreshToken,
  getStoredToken,
  getUnauthenticatedReturnParam,
  isSafeReturnPath,
  isSafeSitePath,
  setStoredImpersonating,
  type AuthHostInfo,
} from './config';
import { forkFromSibling, startForkResponder } from './fork';
import { clearHandoffVerifier, readHandoffVerifier } from './handoff';
import {
  SIGN_IN_LOOP_CODE,
  signIn as startSignIn,
  type SignInOptions,
  type SignInResult,
} from './remote-sign-in';

/**
 * True when the browser is already on `path`. `GET /v1/me` itself returns an
 * action-required envelope while e.g. OIDC is unconfirmed, so a provider
 * mounted above the target page (`/oidc-config`) must not navigate to the
 * page it is already on.
 */
function isCurrentPath(path: string): boolean {
  return typeof window !== 'undefined' && window.location.pathname === path;
}

/** A profile the server refused to act as, with why and what would fix it. */
export interface ProfileLockState {
  /** The locked profile, when known. */
  profileUuid: string | null;
  /** The lock reason (for example `profile_suspended`, `acr_too_low`). */
  reason: string;
  /**
   * What would lift the lock, when the profile list carried it. Null when the
   * lock appeared after the last profile list was fetched (after a page reload
   * the list is not available while locked), in which case only the reason is
   * known.
   */
  remedy: LockRemedy | null;
}

/** Optional extras of `register`. */
export interface RegisterOptions {
  /** The app (uuid) the new session signs in to. */
  app?: string;
}

export interface AuthContextValue {
  /** This tab's access token (mirrors sessionStorage); null when signed out or awaiting profile selection. */
  token: string | null;
  /** The current session view, or null. */
  session: SessionView | null;
  /** The active profile (the one the access token acts as), or null. */
  profile: ProfileView | null;
  /** The principal's profiles with their availability to this session. */
  profiles: ProfileView[];
  /** The signed-in user record from `GET /v1/me`; null until loaded or when signed out. */
  user: UserView | null;
  /**
   * True until the tab's session is established AND any in-flight user-record
   * load has settled. Folding the user load in matters: between a token commit
   * (login, register, email-code verify, handoff, sibling fork) and the
   * `GET /v1/me` answer there is a token but no user, which a consumer such as
   * `RequireAuth` must not mistake for "signed out".
   */
  isLoading: boolean;
  /**
   * Set when reload hydration failed for a transient reason (the API was
   * unreachable, status 0, or answered 5xx). The stored tokens were kept, so
   * the failure is retryable via `retrySession`; null otherwise.
   */
  sessionError: ApiRequestError | null;
  /** Re-runs the reload hydration after a `sessionError`. */
  retrySession: () => Promise<void>;
  /**
   * Which authorization host this deployment signs in against, once
   * `GET /v1/auth/host` has answered: `{ mode: 'local' }` (this deployment is
   * its own host: show `LoginForm`) or `{ mode: 'remote', ... }` (a client app:
   * sign-in runs at the host). Null until discovery resolves.
   */
  authHost: AuthHostInfo | null;
  /**
   * Starts sign-in. In remote mode the tab navigates to the host's authorize
   * page (PKCE and `state` in this tab's sessionStorage) and resumes at
   * `options.returnPath`, default the current path. In local mode it navigates,
   * through `onNavigate`, to the login path (with the configured return
   * parameter). An `automatic` start that is refused as a suspected loop
   * resolves normally and sets `signInError` instead of throwing. Rejects with
   * an `ApiRequestError` when discovery fails.
   */
  signIn: (options?: SignInOptions) => Promise<SignInResult | null>;
  /**
   * Set when a sign-in that started automatically was refused as a suspected
   * loop (the host round trip did not leave the tab signed in) or could not
   * start; the tab stays signed out. Cleared by the next sign-in attempt or
   * token response.
   */
  signInError: ApiRequestError | null;
  /** True when the user holds at least one verified email; false when unverified or signed out. */
  emailVerified: boolean;
  /**
   * True after a sign-in that found no landing profile: the tab holds a
   * refresh token but no access token until `selectProfile` is called.
   */
  selectionRequired: boolean;
  /** Set from a `401 users.profile_unavailable`; cleared by the next successful token response. */
  profileLock: ProfileLockState | null;
  /** True while this tab's session is an impersonation. */
  impersonating: boolean;
  /**
   * Epoch milliseconds at which this tab's access token expires, taken from
   * the last committed token response's `expires_in`; null when unknown
   * (signed out, or the tab was reloaded and no token response has arrived
   * since). An impersonation ends at its token's expiry unless renewed, so
   * the impersonation banner counts down to this.
   */
  accessTokenExpiresAt: number | null;
  login: (
    email: string,
    password: string,
    options?: LoginOptions,
  ) => Promise<TokenResponse>;
  register: (
    email: string,
    password: string,
    givenName: string,
    familyName: string,
    options?: RegisterOptions,
  ) => Promise<TokenResponse>;
  /**
   * `POST /v1/auth/email-code/verify`: signs in with an emailed one-time code.
   * Like `login`, the client commits the token response, so the context's
   * session state follows.
   */
  loginWithEmailCode: (
    email: string,
    code: string,
    options?: LoginOptions,
  ) => Promise<TokenResponse>;
  /**
   * Revokes the server session (best effort), clears this tab, and navigates
   * to the login path. When the access token is expired or absent but a
   * refresh token exists, the session is refreshed once first so the revoke is
   * authenticated; only if that refresh is impossible is the logout local-only.
   */
  logout: () => Promise<void>;
  /**
   * Refresh grant with the chosen profile: lands the tab on `uuid` after a
   * `selection_required` sign-in, or recovers from a profile lock by choosing
   * another profile (the access token itself cannot be used while locked).
   */
  selectProfile: (uuid: string) => Promise<TokenResponse>;
  /** `POST /v1/session/switch`: replaces only this tab's access token and active profile. */
  switchProfile: (uuid: string) => Promise<TokenResponse>;
  /**
   * Exchanges the one-time `#handoff=` code from an OIDC redirect, with the
   * verifier this tab stored when it started the sign-in, in a single
   * `POST /v1/auth/handoff`. Repeat calls with the same code share that one
   * exchange. Fails with `handoff_verifier_missing` when this tab started no
   * sign-in.
   */
  completeHandoff: (code: string) => Promise<TokenResponse>;
  /** Re-reads the session and user record from the server. */
  refreshUser: () => Promise<void>;
  /**
   * Registers the handler that prompts for a step-up when a request answers
   * `409 users.step_up_required`; returns the unregister function. See
   * `StepUpHandler`.
   */
  registerStepUpHandler: (handler: StepUpHandler | null) => () => void;
}

const AuthContext = createContext<AuthContextValue | null>(null);

interface AuthSnapshot {
  session: SessionView | null;
  profile: ProfileView | null;
  profiles: ProfileView[];
  selectionRequired: boolean;
}

const SIGNED_OUT: AuthSnapshot = {
  session: null,
  profile: null,
  profiles: [],
  selectionRequired: false,
};

function snapshotOf(source: TokenResponse): AuthSnapshot {
  return {
    session: source.session,
    profile: source.profile,
    profiles: source.profiles,
    selectionRequired: source.selection_required,
  };
}

function snapshotOfInfo(info: SessionInfo): AuthSnapshot {
  return {
    session: info.session,
    profile: info.profile,
    profiles: info.profiles,
    selectionRequired: false,
  };
}

export interface AuthProviderProps {
  children: React.ReactNode;
  /**
   * Called by the provider when it needs to navigate (e.g., after logout).
   * The consumer (Next.js app, React Router app, etc.) injects framework-
   * specific navigation here. Defaults to a no-op so the provider is usable
   * in isolation (stories, tests).
   */
  onNavigate?: (path: string) => void;
  /**
   * Site-relative path `logout()` navigates to. Defaults to the login route
   * (`USERS_GUI_ROUTES.login`); an invalid value logs an error and falls back to the
   * default. Note the provider navigates through `onNavigate`, while the
   * request layer's unauthenticated handling goes through
   * `configureUsersApi({ onUnauthenticated | unauthenticatedRedirectUrl })`;
   * apps with a router should set both.
   */
  loginPath?: string;
  /**
   * The step-up prompt, registered while the provider is mounted. Equivalent
   * to calling `registerStepUpHandler` yourself. Memoize it: a new function
   * identity re-registers.
   */
  stepUpHandler?: StepUpHandler;
}

export function AuthProvider({
  children,
  onNavigate,
  loginPath,
  stepUpHandler,
}: AuthProviderProps) {
  const navigate = onNavigate ?? (() => {});
  let resolvedLoginPath = DEFAULT_UNAUTHENTICATED_REDIRECT_URL;
  if (loginPath !== undefined) {
    if (isSafeSitePath(loginPath)) {
      resolvedLoginPath = loginPath;
    } else {
      console.error('[auth] rejected unsafe loginPath', loginPath);
    }
  }
  const [token, setToken] = useState<string | null>(null);
  const [snapshot, setSnapshot] = useState<AuthSnapshot>(SIGNED_OUT);
  const [user, setUser] = useState<UserView | null>(null);
  const [profileLock, setProfileLock] = useState<ProfileLockState | null>(null);
  const [accessTokenExpiresAt, setAccessTokenExpiresAt] = useState<
    number | null
  >(null);
  const [isLoading, setIsLoading] = useState(true);
  // True while at least one `GET /v1/me` is in flight (see `loadUser`).
  const [userLoading, setUserLoading] = useState(false);
  const [sessionError, setSessionError] = useState<ApiRequestError | null>(
    null,
  );
  const [authHost, setAuthHost] = useState<AuthHostInfo | null>(
    getCachedAuthHost,
  );
  const [signInError, setSignInError] = useState<ApiRequestError | null>(null);

  // Refs let the long-lived event subscription read current values without
  // re-subscribing on every render.
  const navigateRef = useRef(navigate);
  navigateRef.current = navigate;
  const snapshotRef = useRef(snapshot);
  snapshotRef.current = snapshot;
  const userSessionRef = useRef<string | null>(null);
  const hydratedRef = useRef(false);
  const handoffsRef = useRef(new Map<string, Promise<TokenResponse>>());
  // In-flight user loads; the loading flag stays up until the last settles.
  const userLoadsRef = useRef(0);
  // The in-flight administrator restore after an impersonation ended; shared
  // so the event reaction and a concurrent hydrate do not each spend the
  // refresh token.
  const restoreRef = useRef<Promise<void> | null>(null);
  // True from the moment `logout` begins until it has cleared local state.
  // WHY: logout itself drives refreshes (restore, administrator revoke) whose
  // token_response events would otherwise repopulate the state it is about to
  // clear. IMPLIES events are not mirrored into state while this is set.
  const loggingOutRef = useRef(false);
  // Bumped when a logout begins. WHY: a `GET /v1/me` or hydration started
  // before the logout can settle after it. IMPLIES such a late result sees a
  // different generation and is dropped instead of re-populating user state.
  const logoutGenRef = useRef(0);
  // The in-flight logout, so a repeated call shares it rather than racing.
  const logoutRef = useRef<Promise<void> | null>(null);

  /**
   * Loads `GET /v1/me`. An action-required answer navigates (the session
   * stays intact); other failures are logged, because a missing user record
   * must not invalidate a session the server just accepted. A 401 has
   * already been handled by the request pipeline.
   */
  const loadUser = useCallback(async () => {
    // Raised synchronously, in the same batch as the token commit that
    // triggered the load, so no render sees "token present, user not loaded,
    // not loading". This IMPLIES RequireAuth waits instead of redirecting.
    userLoadsRef.current += 1;
    setUserLoading(true);
    const gen = logoutGenRef.current;
    try {
      const loaded = await api.me.get();
      // A logout began while this load was in flight: committing the record
      // would show a signed-out tab as signed in.
      if (gen === logoutGenRef.current) setUser(loaded);
    } catch (err) {
      if (err instanceof ApiActionRequiredError) {
        // Action-required: navigate, don't alarm. The user just needs to
        // finish an out-of-band step (e.g. email verification).
        if (!isCurrentPath(err.path)) navigateRef.current(err.path);
      } else if (!(err instanceof ApiRequestError && err.status === 401)) {
        // A 401 is the request pipeline's business (refresh / sign-out).
        console.error('[auth] could not load the user record', err);
      }
    } finally {
      // Settled in every outcome (success, action-required, failure): drop
      // the flag only when no overlapping load remains, else a fast load
      // would end loading while a slower one is still pending.
      userLoadsRef.current -= 1;
      if (userLoadsRef.current === 0) setUserLoading(false);
    }
  }, []);

  /**
   * Restores the administrator session after the request layer dropped a dead
   * impersonation token. The tab holds the administrator's refresh lineage but
   * no access token, so `session.get` repairs it through the refresh grant;
   * the committed token response reaches state through the event subscription.
   * Never rejects: a dead lineage was already signed out by the pipeline, and
   * a transient failure leaves the tokens for the next call to retry.
   */
  const restoreAdministrator = useCallback((): Promise<void> => {
    if (restoreRef.current) return restoreRef.current;
    const pending = api.session
      .get()
      .then(() => undefined)
      .catch((err: unknown) => {
        if (!(err instanceof ApiRequestError && err.status === 401)) {
          console.error('[auth] could not restore the administrator session', err);
        }
      })
      .finally(() => {
        restoreRef.current = null;
      });
    restoreRef.current = pending;
    return pending;
  }, []);

  // Mirror tab-session events (token commits, sign-outs, locks) into state.
  useEffect(() => {
    return subscribeSessionEvents((event: SessionEvent) => {
      if (loggingOutRef.current && event.type !== 'signed_out') {
        // WHY: logout is clearing this tab and may itself cause refreshes
        // (restoring the administrator to revoke it). IMPLIES those commits
        // and ended-impersonation reactions must not repopulate user,
        // snapshot or token state, nor start another restore. A sign-out
        // event still falls through: it only clears.
        return;
      }
      if (event.type === 'impersonation_ended') {
        // The impersonation token is gone and no replay happened. The
        // displayed token is stale, so clear it; the snapshot is left until
        // the restored administrator session replaces it, so the UI never
        // shows the impersonated profile's data under the administrator's
        // identity. This IMPLIES the banner stays until the restore commits.
        setToken(null);
        void restoreAdministrator();
        return;
      }
      if (event.type === 'token_response') {
        const next = snapshotOf(event.response);
        setSnapshot(next);
        setToken(getStoredToken());
        // A committed response means the acting profile is usable again.
        setProfileLock(null);
        setSignInError(null);
        // A token response without an access token (selection required) has
        // no expiry to track; otherwise the deadline is now plus the lifetime.
        setAccessTokenExpiresAt(
          event.response.access_token
            ? Date.now() + event.response.expires_in * 1000
            : null,
        );
        const sessionUuid = event.response.session?.uuid ?? null;
        if (sessionUuid !== userSessionRef.current) {
          // A different session (sign-in, impersonation start or end) can
          // belong to a different user; a rotation of the same session
          // cannot, so it keeps the loaded record instead of refetching.
          userSessionRef.current = sessionUuid;
          if (event.response.access_token) void loadUser();
          else setUser(null);
        }
      } else if (event.type === 'sign_in_failed') {
        setSignInError(event.error);
      } else if (event.type === 'signed_out') {
        // The request pipeline already cleared storage and ran the configured
        // unauthenticated handler (the single navigation point).
        userSessionRef.current = null;
        setSnapshot(SIGNED_OUT);
        setToken(null);
        setUser(null);
        setProfileLock(null);
        // No token left, so no deadline.
        setAccessTokenExpiresAt(null);
      } else {
        // profile_unavailable: the remedy lives on the profile list entry,
        // which the lock response itself does not carry.
        const known = snapshotRef.current.profiles.find(
          (p) => p.uuid === event.profileUuid,
        );
        setProfileLock({
          profileUuid: event.profileUuid,
          reason: event.reason,
          remedy: known?.lock?.remedy ?? null,
        });
      }
    });
  }, [loadUser, restoreAdministrator]);

  // Offer this tab's access token to sibling tabs that start with none. An
  // impersonation is not offered: the server refuses to fork it.
  useEffect(() => {
    return startForkResponder(() =>
      snapshotRef.current.session?.impersonating ? null : getStoredToken(),
    );
  }, []);

  /**
   * Establishes the tab's session from storage (reload) or a sibling tab
   * (new tab). Shared by the mount effect and `retrySession`.
   */
  const establishSession = useCallback(async (): Promise<void> => {
    // Session calls go to the authorization host once it is known, so find out
    // first. A failure keeps the stored tokens and offers a retry: the tab is
    // not known to be signed out.
    try {
      setAuthHost(await discoverAuthHost());
    } catch (err) {
      setSessionError(
        err instanceof ApiRequestError
          ? err
          : new ApiRequestError('network_error', 'Could not reach the API server.', 0),
      );
      return;
    }
    const pendingProfiles =
      !getStoredToken() && getStoredRefreshToken()
        ? readPendingSelectionProfiles()
        : null;
    if (pendingProfiles) {
      // A reload mid-selection: a refresh token, no access token, and the
      // profile list the sign-in stored. `session.get` would need a profile
      // to refresh with and would end the tab session, so restore the
      // selection state instead. This IMPLIES RequireAuth routes to the picker
      // and no user record is loaded until a profile is chosen.
      setSnapshot({
        session: null,
        profile: null,
        profiles: pendingProfiles,
        selectionRequired: true,
      });
      setToken(null);
    } else if (getStoredToken() || getStoredRefreshToken()) {
      // A reload: the tab's storage survived. `session.get` also repairs an
      // expired access token through the refresh lineage.
      const gen = logoutGenRef.current;
      try {
        const info = await api.session.get();
        // WHY: a logout began during hydration. IMPLIES its result is dropped
        // so it cannot revive the signed-out tab.
        if (gen !== logoutGenRef.current) return;
        setSnapshot(snapshotOfInfo(info));
        setToken(getStoredToken());
        const sessionUuid = info.session?.uuid ?? null;
        // A refresh during `session.get` already started the user load for
        // this session through the event subscription; loading again would
        // fetch the same record twice.
        if (userSessionRef.current !== sessionUuid) {
          userSessionRef.current = sessionUuid;
          await loadUser();
        }
      } catch (err) {
        if (err instanceof ApiActionRequiredError) {
          // Action-required: navigate, don't alarm. Keeps the tokens.
          if (!isCurrentPath(err.path)) navigateRef.current(err.path);
        } else if (
          err instanceof ApiRequestError &&
          err.code === USERS_ERROR_CODES.impersonationEnded
        ) {
          // The stored impersonation token had expired across the reload. The
          // pipeline dropped it without replaying; the administrator's
          // lineage is intact, so restore it instead of treating the tab as
          // unusable (the generic branch below would wipe that lineage).
          await restoreAdministrator();
          setToken(getStoredToken());
        } else if (
          err instanceof ApiRequestError &&
          err.code === USERS_ERROR_CODES.profileUnavailable
        ) {
          // The lock event already populated `profileLock`; the tokens stay
          // so the user can pick another profile or follow the remedy.
          setToken(getStoredToken());
        } else if (
          err instanceof ApiRequestError &&
          (err.status === 0 || err.status >= 500)
        ) {
          // Unreachable API (status 0) or a server fault: the session may be
          // perfectly healthy, so wiping it would turn an outage into a
          // forced re-login. Keep the tokens and surface a retryable error;
          // this IMPLIES consumers show a retry affordance instead of
          // treating the tab as signed out.
          setToken(getStoredToken());
          setSessionError(err);
        } else {
          // Any other failure (an authentication failure the pipeline did not
          // already handle, or an unclassifiable error): the stored session
          // is unusable. Drop it so the tab starts clean rather than
          // half-signed-in.
          clearStoredSession();
          setToken(null);
        }
      }
    } else {
      // A new tab: ask sibling tabs for a session to fork. No answer in
      // time leaves the tab signed out. The fork's token response reaches
      // state through the event subscription above.
      await forkFromSibling();
    }
  }, [loadUser, restoreAdministrator]);

  // Establish the tab's session once on mount.
  useEffect(() => {
    // Guard against a development double-invocation: the work is idempotent
    // but the fork request would otherwise be sent twice.
    if (hydratedRef.current) return;
    hydratedRef.current = true;
    void establishSession().finally(() => setIsLoading(false));
  }, [establishSession]);

  const retrySession = useCallback(async () => {
    // Back to loading so RequireAuth shows the spinner rather than the stale
    // error while the retry is in flight.
    setSessionError(null);
    setIsLoading(true);
    try {
      await establishSession();
    } finally {
      setIsLoading(false);
    }
  }, [establishSession]);

  const login = useCallback(
    (email: string, password: string, options?: LoginOptions) =>
      // The client commits the response; the event subscription updates state.
      api.auth.login(email, password, options),
    [],
  );

  const register = useCallback(
    (
      email: string,
      password: string,
      givenName: string,
      familyName: string,
      options?: RegisterOptions,
    ) =>
      // Register answers 201 with the new session's token response, so there
      // is no follow-up login.
      api.auth.register({
        email,
        password,
        given_name: givenName,
        family_name: familyName,
        // Only send `app` when set: an absent field means "no app", and an
        // explicit undefined must not reach the wire body.
        ...(options?.app ? { app: options.app } : {}),
      }),
    [],
  );

  const loginWithEmailCode = useCallback(
    (email: string, code: string, options?: LoginOptions) =>
      // The client commits the response; the event subscription updates state.
      api.auth.verifyEmailCode({ email, code, ...options }),
    [],
  );

  const runLogout = useCallback(async (): Promise<void> => {
    // WHY: a restore in flight (from an ended impersonation) holds the single
    // shared refresh. IMPLIES logout waits for it so the restore and the
    // revoke below spend one refresh rather than racing two.
    const restoreInFlight = restoreRef.current;
    if (restoreInFlight) await restoreInFlight;
    // The snapshot is unreliable when a restore just ran (its commit was
    // ignored above), so then only the stored token's own state decides.
    const impersonating =
      getStoredImpersonating() ||
      (!restoreInFlight && snapshotRef.current.session?.impersonating === true);
    let firstRevoked = false;
    try {
      await api.session.logout();
      firstRevoked = true;
    } catch (err) {
      if (
        err instanceof ApiRequestError &&
        err.status === 401 &&
        getStoredRefreshToken()
      ) {
        // The logout call skips the pipeline's refresh, so an expired or
        // absent access token answers 401 even though the session is alive
        // server-side. Refresh once (`session.get` rotates through the shared
        // refresh lineage on a 401) and retry, so the server session is
        // actually revoked rather than left alive behind a local sign-out.
        try {
          await api.session.get();
          await api.session.logout();
        } catch (retryErr) {
          if (
            retryErr instanceof ApiRequestError &&
            retryErr.code === 'users.impersonation_ended'
          ) {
            // WHY: the expired token was an impersonation token, so the
            // pipeline refused to refresh/replay it (it would run as the
            // administrator) and dropped it, keeping the administrator's
            // lineage. IMPLICATION: the administrator session is still alive
            // server-side; skipping its revoke would leave it open behind a
            // local sign-out. Restore it (this session.get now refreshes
            // through the administrator lineage) and revoke it explicitly.
            try {
              await api.session.get();
              await api.session.logout();
            } catch (adminErr) {
              // WHY: the restore or revoke failed (dead lineage, outage).
              // IMPLICATION: local-only logout; local state is cleared below.
              console.error(
                '[auth] logout is local-only; administrator revoke failed',
                adminErr,
              );
            }
          } else {
            // Refresh or the retried revoke failed (dead lineage, outage): the
            // logout is then local-only. The server session may outlive this
            // tab until it expires, but the user is still signed out here.
            console.error('[auth] logout is local-only; revoke failed', retryErr);
          }
        }
      } else {
        // An unreachable server must not trap the user in a signed-in UI,
        // and with no refresh token there is nothing to authenticate a
        // retry: the logout is local-only. Local sign-out below still runs.
        console.error('[auth] logout request failed', err);
      }
    }
    if (firstRevoked && impersonating) {
      // WHY: the first logout revoked only the impersonation session; the
      // administrator's own session (the tab's retained refresh lineage) is
      // still alive server-side. IMPLIES that, without this step, a local
      // sign-out would leave the administrator session open. The token must
      // never be replayed as the administrator, so the impersonation token
      // and its marker are dropped first (as `impersonations.end` does) and
      // the administrator token is re-obtained through the refresh lineage.
      try {
        clearStoredToken();
        setStoredImpersonating(false);
        await api.session.get();
        await api.session.logout();
      } catch (adminErr) {
        // WHY: the restore or revoke failed (dead lineage, outage).
        // IMPLIES a local-only logout: the administrator session may outlive
        // this tab until it expires, but local state is still cleared below.
        console.error(
          '[auth] logout is local-only; administrator revoke failed',
          adminErr,
        );
      }
    }
    // Local state is cleared in every case above.
    clearStoredSession();
    userSessionRef.current = null;
    setSnapshot(SIGNED_OUT);
    setToken(null);
    setUser(null);
    setProfileLock(null);
    setAccessTokenExpiresAt(null);
    navigateRef.current(resolvedLoginPath);
  }, [resolvedLoginPath]);

  const logout = useCallback((): Promise<void> => {
    // A repeated call shares the in-flight logout instead of racing a second
    // restore/revoke against it.
    if (logoutRef.current) return logoutRef.current;
    loggingOutRef.current = true;
    logoutGenRef.current += 1;
    const pending = runLogout().finally(() => {
      loggingOutRef.current = false;
      logoutRef.current = null;
    });
    logoutRef.current = pending;
    return pending;
  }, [runLogout]);


  const selectProfile = useCallback((uuid: string) => {
    const refreshToken = getStoredRefreshToken();
    if (!refreshToken) {
      // Without this tab's refresh token there is no grant to make.
      return Promise.reject(
        new ApiRequestError(
          'unauthenticated',
          'Sign in to choose a profile.',
          401,
        ),
      );
    }
    return api.auth.token({
      grant_type: 'refresh_token',
      refresh_token: refreshToken,
      profile_uuid: uuid,
    });
  }, []);

  const switchProfile = useCallback(
    (uuid: string) => api.session.switch(uuid),
    [],
  );

  const completeHandoff = useCallback((code: string) => {
    // One exchange per code: a double-invoked effect (or a re-render) must not
    // send a second request, which the server would refuse as spent after the
    // first cleared this tab's verifier.
    const existing = handoffsRef.current.get(code);
    if (existing) return existing;
    const exchange = (async () => {
      // The redemption goes to the authorization host in remote mode, so the
      // host must be known before the call, however early the callback page
      // runs relative to the provider's own discovery.
      await discoverAuthHost();
      const verifier = readHandoffVerifier();
      if (!verifier) {
        throw new ApiRequestError(
          USERS_ERROR_CODES.handoffVerifierMissing,
          'This sign-in was not started in this browser tab. Please start again from the sign-in page.',
          0,
        );
      }
      try {
        return await api.auth.handoff(code, verifier);
      } finally {
        // Single use: whatever the outcome, this attempt's verifier is spent.
        clearHandoffVerifier();
      }
    })();
    handoffsRef.current.set(code, exchange);
    return exchange;
  }, []);

  const refreshUser = useCallback(async () => {
    const gen = logoutGenRef.current;
    try {
      const info = await api.session.get();
      // A logout began while this refresh was in flight: drop the result.
      if (gen !== logoutGenRef.current) return;
      setSnapshot(snapshotOfInfo(info));
      setToken(getStoredToken());
      await loadUser();
    } catch (err) {
      if (err instanceof ApiActionRequiredError) {
        // Action-required: navigate, don't alarm; the session stays intact.
        if (!isCurrentPath(err.path)) navigateRef.current(err.path);
      } else if (!(err instanceof ApiRequestError && err.status === 401)) {
        // 401s were handled (and signed the tab out) by the request pipeline.
        console.error('[auth] could not refresh the session', err);
      }
    }
  }, [loadUser]);

  const signIn = useCallback(
    async (options?: SignInOptions): Promise<SignInResult | null> => {
      setSignInError(null);
      let result: SignInResult;
      try {
        result = await startSignIn(options);
      } catch (err) {
        if (
          options?.automatic &&
          err instanceof ApiRequestError &&
          err.code === SIGN_IN_LOOP_CODE
        ) {
          setSignInError(err);
          return null;
        }
        throw err;
      }
      if (result.mode === 'local') {
        // Local mode: the login route shows `LoginForm`, whose sign-in names
        // the app itself. Carry the return path the way the 401 redirect does.
        let target = resolvedLoginPath;
        const param = getUnauthenticatedReturnParam();
        const returnPath =
          options?.returnPath ??
          (typeof window === 'undefined'
            ? '/'
            : window.location.pathname + window.location.search);
        if (param !== null && isSafeReturnPath(returnPath)) {
          target += `${target.includes('?') ? '&' : '?'}${param}=${encodeURIComponent(returnPath)}`;
        }
        navigateRef.current(target);
      }
      return result;
    },
    [resolvedLoginPath],
  );

  const registerStepUpHandler = useCallback(
    (handler: StepUpHandler | null) => setStepUpHandler(handler),
    [],
  );

  useEffect(() => {
    if (!stepUpHandler) return undefined;
    // Registered for the provider's lifetime; the returned cleanup only
    // clears the slot if no one replaced this handler meanwhile.
    return setStepUpHandler(stepUpHandler);
  }, [stepUpHandler]);

  const value: AuthContextValue = useMemo(
    () => ({
      token,
      session: snapshot.session,
      profile: snapshot.profile,
      profiles: snapshot.profiles,
      user,
      // A pending user load counts as loading (see `AuthContextValue`).
      isLoading: isLoading || userLoading,
      sessionError,
      retrySession,
      authHost,
      signIn,
      signInError,
      emailVerified: user?.email_verified ?? false,
      selectionRequired: snapshot.selectionRequired,
      profileLock,
      impersonating: snapshot.session?.impersonating ?? false,
      accessTokenExpiresAt,
      login,
      register,
      loginWithEmailCode,
      logout,
      selectProfile,
      switchProfile,
      completeHandoff,
      refreshUser,
      registerStepUpHandler,
    }),
    [
      token,
      snapshot,
      user,
      isLoading,
      userLoading,
      sessionError,
      retrySession,
      authHost,
      signIn,
      signInError,
      profileLock,
      accessTokenExpiresAt,
      login,
      register,
      loginWithEmailCode,
      logout,
      selectProfile,
      switchProfile,
      completeHandoff,
      refreshUser,
      registerStepUpHandler,
    ],
  );

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth(): AuthContextValue {
  const context = useContext(AuthContext);
  if (!context) {
    throw new Error('useAuth must be used within an AuthProvider');
  }
  return context;
}

/**
 * Like {@link useAuth} but returns `null` if no `AuthProvider` is mounted
 * rather than throwing. Used by pages that render in both authenticated
 * and pre-auth contexts — e.g. `/oidc-config`, which is reachable during
 * the initial setup flow (no provider mounted) AND post-confirmation
 * (provider mounted, possibly with an admin session).
 */
export function useOptionalAuth(): AuthContextValue | null {
  return useContext(AuthContext);
}

/**
 * Registers `handler` as the step-up prompt while the calling component is
 * mounted. The prompt UI (a dialog offering password, emailed code or OIDC)
 * calls `api.session.stepUp.*` and resolves with the fresh access token.
 * Must be used under an `AuthProvider`. Memoize `handler`; a new identity
 * re-registers.
 */
export function useStepUpHandler(handler: StepUpHandler | null): void {
  const { registerStepUpHandler } = useAuth();
  useEffect(() => {
    if (!handler) return undefined;
    return registerStepUpHandler(handler);
  }, [handler, registerStepUpHandler]);
}

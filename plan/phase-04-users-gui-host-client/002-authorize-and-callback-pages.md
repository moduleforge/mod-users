# Authorize And Callback Pages

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

Add the host-side `AuthorizePage`, the client-side `AuthCallbackPage`, their standard routes, and a generic route helper so an mfgen-generated app mounts users-gui's pages without hand-written login code. Update `gui/README.md`. Implementation task; security review applies.

## Requirements

1. **Routes** (`gui/src/lib/routes.ts`): `authorize: '/auth/authorize'` and `authCallback: '/auth/callback'`, both documented as backend-fixed (the host builds the callback URL; client apps navigate to the authorize URL). Use the exact names the contract doc gives (`USERS_GUI_ROUTES.authCallback`).
2. **`AuthorizePage`** (host side): reads `client_id`, `code_challenge`, `code_challenge_method` and `state` from its props (the app passes the parsed query; the library reads no router). Validates their shape before any network call. Obtains the host session in this order: the tab's own token; a sibling host tab through the existing fork; the host cookie (calling authorize as a same-origin request with `credentials: 'same-origin'`, through the per-request credentials option the core task added, never `'include'`); otherwise renders `LoginForm` and continues after sign-in. Calls `POST /v1/session/authorize`, then performs a top-level navigation to the returned `redirect_url` (never to a client-supplied URL). Renders the authorize error cases with the existing error/alert components and the existing `users.app_login_not_granted` copy; a step-up action goes through `StepUpDialog`.
3. **`AuthCallbackPage`** (client side): reads the fragment, scrubs it at once with `history.replaceState`, checks `state` against the tab's stored value (mismatch or missing: refuse, clear the stored verifier, show an error), redeems with `POST {host}/v1/auth/handoff {code, verifier}`, stores the tokens through the existing per-tab storage, clears verifier and state, and reports success through a router-agnostic callback prop (`onComplete(returnPath)`) using the stored safe return path. A second load of the same URL does nothing harmful.
4. **Route helper**: export a router-agnostic table of the standard pages (for example `usersGuiPages(): Array<{path, Component, kind}>` or `USERS_GUI_PAGES`) covering the existing standard pages plus the two new ones, so a generated app maps it onto its router in one place. Include short React Router and Next.js examples in `gui/README.md`. State whether mfgen's GUI templates must change to use it; it is not expected (an app mounts it once), and if it is, report it rather than changing mfgen.
5. Ladle stories for both pages (`gui/src/stories`), following the existing story pattern.
6. **`gui/README.md`**: document `authHostUrl`, discovery, the remote sign-in, the two pages, the routes, the route helper, the per-tab contract (unchanged), the host cookie's role on the authorize page (a same-origin request from the host GUI, which is served from the same origin as the host API), and that client apps read tokens only through users-gui.
7. **Tests** (`bun test`): `AuthorizePage` token-source order (tab, sibling, cookie, login form), authorize sent with `credentials: 'same-origin'`, input validation, error rendering, and that it navigates only to the server's `redirect_url`; `AuthCallbackPage` state mismatch refusal, fragment scrub before redemption, token storage only in `sessionStorage`, verifier cleared, idempotent reload; route table contents.

## Validation

- `make build.gui`, the gui lint target and `cd gui && bun test` pass.
- `grep -n "authCallback\|authorize" gui/src/lib/routes.ts` shows both routes.
- `gui/README.md` mentions `AuthorizePage`, `AuthCallbackPage`, `authHostUrl` and the route helper.

## Metadata

architectural_impact: true

## Assumptions

- The GUI host client core task is merged.

## References

- [Auth host design note](../notes/auth-host-design.md) — steps 4 to 8 of the managed sequence.
- `gui/src/components/oidc-callback-page.tsx` — the existing fragment-handoff page to mirror.
- `gui/src/components/login-form.tsx`, `gui/src/components/step-up-dialog.tsx`, `gui/src/lib/fork.ts`, `gui/src/lib/routes.ts`, `gui/README.md`.

## Checkpoint hints

- After `AuthCallbackPage` and its tests.
- After `AuthorizePage` and its tests.
- After the route helper, stories and README.

## Status

- Outcome: succeeded (2026-12-01).
- Validation: `make build.gui`, `make lint.gui` (tsc) and `cd gui && bun test` (630 pass, 0 fail) pass; `grep` shows `authorize` and `authCallback` in `gui/src/lib/routes.ts`; `gui/README.md` mentions `AuthorizePage`, `AuthCallbackPage`, `authHostUrl` and `usersGuiPages()`.
- Source: `gui/src/components/authorize-page.tsx`, `gui/src/components/auth-callback-page.tsx`, `gui/src/lib/authorize-request.ts`, `gui/src/lib/pages.ts`, `gui/src/lib/routes.ts`, `gui/src/lib/sign-in.ts`, `gui/src/index.ts`, `gui/src/stories/AuthorizePage.stories.tsx`, `gui/src/stories/AuthCallbackPage.stories.tsx`, `gui/README.md`.
- Decisions: authorize is two-step (`confirmation_required`, then `confirm: true` after the user's Continue); the page mounts its own `StepUpDialog`; a sign-in with no landing profile still re-runs authorize (host cookie path); the callback page treats a fragment-less load in a signed-in tab as already complete.
- mfgen: no GUI template change is needed for the route helper; mfgen sources hold no users-gui references.

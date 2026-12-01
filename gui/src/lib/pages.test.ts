import { describe, expect, test } from 'bun:test';
import { AuthCallbackPage } from '../components/auth-callback-page';
import { AuthorizePage } from '../components/authorize-page';
import { OidcCallbackPage } from '../components/oidc-callback-page';
import { usersGuiPages } from './pages';
import { USERS_GUI_ROUTES } from './routes';

describe('usersGuiPages', () => {
  const pages = usersGuiPages();
  const byPath = new Map(pages.map((p) => [p.path, p]));

  test('every path is a unique standard route', () => {
    const standard = new Set<string>(Object.values(USERS_GUI_ROUTES));
    expect(byPath.size).toBe(pages.length);
    for (const page of pages) expect(standard.has(page.path)).toBe(true);
  });

  test('covers every standard route except the account home, which has no library page', () => {
    const missing = Object.values(USERS_GUI_ROUTES).filter((p) => !byPath.has(p));
    expect(missing).toEqual([USERS_GUI_ROUTES.account]);
  });

  test('maps the two sign-in pages to their routes and kinds', () => {
    expect(byPath.get(USERS_GUI_ROUTES.authorize)).toEqual({
      path: '/auth/authorize',
      Component: AuthorizePage,
      kind: 'host',
    });
    expect(byPath.get(USERS_GUI_ROUTES.authCallback)).toEqual({
      path: '/auth/callback',
      Component: AuthCallbackPage,
      kind: 'client',
    });
  });

  test('keeps the OIDC return page', () => {
    expect(byPath.get(USERS_GUI_ROUTES.oidcReturn)?.Component).toBe(OidcCallbackPage);
  });

  test('every entry has a component and a known kind', () => {
    for (const page of pages) {
      expect(['public', 'authenticated', 'host', 'client']).toContain(page.kind);
      expect(page.Component).toBeDefined();
    }
  });

  test('each call returns a fresh array', () => {
    expect(usersGuiPages()).not.toBe(usersGuiPages());
  });
});

import type { Story } from '@ladle/react';
import { AuthorizePage } from '../components/authorize-page';
import { AuthProvider } from '../lib/auth-context';
import { SignedInStory, STORY_PERSONAL, storyError } from './story-support';

// The page validates its query, then calls `POST /v1/session/authorize`. The
// stories script that call so each outcome renders without a running host. The
// successful answer is not scripted: it navigates the tab to the client app.

const QUERY = {
  client_id: 'app-todo',
  code_challenge: 'x'.repeat(43),
  code_challenge_method: 'S256',
  state: 'story-state',
};

/** The cookie path's first answer: the user confirms the account before a code is issued. */
export const ConfirmAccount: Story = () => (
  <SignedInStory
    profiles={[STORY_PERSONAL]}
    routes={{
      'POST /v1/session/authorize': () => ({
        confirmation_required: true,
        account: { email: 'ada@example.test', profile: null },
        client_app: { client_id: 'app-todo', name: 'Todo App' },
      }),
    }}
  >
    <AuthorizePage query={QUERY} onCancel={() => console.log('cancelled')} />
  </SignedInStory>
);

/** The account holds no `login` grant on the client app. */
export const NotGranted: Story = () => (
  <SignedInStory
    profiles={[STORY_PERSONAL]}
    routes={{
      'POST /v1/session/authorize': () =>
        storyError(403, 'forbidden', 'No access.', [
          { field: '', code: 'users.app_login_not_granted', message: 'No access.' },
        ]),
    }}
  >
    <AuthorizePage query={QUERY} />
  </SignedInStory>
);

/** No live host session: the page shows the login form. */
export const SignedOut: Story = () => (
  <SignedInStory
    profiles={[STORY_PERSONAL]}
    routes={{
      'POST /v1/session/authorize': () => storyError(401, 'unauthenticated', 'Sign in.'),
    }}
  >
    <AuthorizePage query={QUERY} />
  </SignedInStory>
);

/** A malformed link is refused before any call is made. */
export const InvalidLink: Story = () => (
  <AuthProvider>
    <AuthorizePage query={{ client_id: 'app-todo', code_challenge: 'short' }} />
  </AuthProvider>
);

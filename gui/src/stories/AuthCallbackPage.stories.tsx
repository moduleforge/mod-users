import type { Story } from '@ladle/react';
import { AuthCallbackPage } from '../components/auth-callback-page';
import { AuthProvider } from '../lib/auth-context';

// The page reads `#code=..&state=..` from the URL fragment and checks `state`
// against the value the tab stored when it started the sign-in. These stories
// set the fragment before the page mounts; with no sign-in started in this tab
// there is no stored `state`, so the page refuses the callback.

function Callback() {
  return (
    <AuthProvider>
      <AuthCallbackPage
        onComplete={(returnPath) => console.log('complete', returnPath)}
        onError={(message) => console.log('error', message)}
        onSelectionRequired={(selectProfilePath, returnPath) =>
          console.log('select a profile at', selectProfilePath, 'then resume', returnPath)
        }
      />
    </AuthProvider>
  );
}

/** A callback this tab did not start: the `state` does not match, so it is refused. */
export const StateMismatch: Story = () => {
  window.location.hash = '#code=demo-code&state=not-this-tabs-state';
  return <Callback />;
};

/** The page opened with no fragment and no session. */
export const NoFragment: Story = () => {
  window.location.hash = '';
  return <Callback />;
};

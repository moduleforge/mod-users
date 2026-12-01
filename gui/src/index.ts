// ─── API client ──────────────────────────────────────────────────────────────
export {
  createUsersClient,
  api,
  API_BASE_URL,
  ApiRequestError,
  ApiActionRequiredError,
  fetchProviders,
  commitTokenResponse,
  subscribeSessionEvents,
  setStepUpHandler,
  USERS_ERROR_CODES,
  STEP_UP_REQUIRED_ACTION,
} from './lib/api';
export type {
  UsersClient,
  UsersClientOptions,
  ApiError,
  ApiErrorResponse,
  FieldErrorData,
  ApiAction,
  ApiActionResponse,
  RequestOptions,
  TokenResponse,
  AnonymousTokenResponse,
  SessionView,
  SessionInfo,
  ProfileView,
  PartyView,
  ProfileLock,
  LockRemedy,
  LockRemedyKind,
  OIDCProvider,
  RegisterRequest,
  LoginOptions,
  AnonymousRequest,
  EmailCodePurpose,
  EmailCodeRequest,
  EmailCodeVerifyRequest,
  ForgotPasswordRequest,
  ResetPasswordRequest,
  RefreshTokenRequest,
  AuthorizeURL,
  AuthorizeRequest,
  AuthorizeRedirect,
  AuthorizeConfirmation,
  AuthorizeResponse,
  StartImpersonationRequest,
  UserView,
  UpdateMeRequest,
  ProfileList,
  IdentifierView,
  IdentifierList,
  AddIdentifierRequest,
  CredentialView,
  CredentialList,
  AddPasswordRequest,
  AddSSHKeyRequest,
  PatchCredentialRequest,
  SelfSession,
  SessionList,
  UpgradeRequest,
  BootstrapStatus,
  BootstrapOperator,
  BootstrapRequest,
  AuditEntry,
  AuditListResponse,
  StepUpHandler,
  StepUpRequest,
  SessionEvent,
  SignOutReason,
} from './lib/api';

// ─── Runtime configuration ───────────────────────────────────────────────────
export {
  configureUsersApi,
  resetUsersApiConfig,
  getApiBaseUrl,
  getAuthHostUrl,
  getStoredToken,
  clearStoredToken,
  getTokenStorageKey,
  USERS_TOKEN_KEY,
} from './lib/config';
export type {
  UsersApiConfig,
  UnauthenticatedContext,
  AuthHostInfo,
} from './lib/config';

// ─── Authorization host: discovery and remote sign-in ────────────────────────
export { discoverAuthHost } from './lib/auth-host';
export {
  signIn,
  AUTOMATIC_SIGN_IN_WINDOW_MS,
  SIGN_IN_LOOP_CODE,
} from './lib/remote-sign-in';
export type { SignInOptions, SignInResult } from './lib/remote-sign-in';

// ─── Auth context ─────────────────────────────────────────────────────────────
export {
  AuthProvider,
  useAuth,
  useOptionalAuth,
  useStepUpHandler,
} from './lib/auth-context';
export type {
  AuthContextValue,
  AuthProviderProps,
  ProfileLockState,
  RegisterOptions,
} from './lib/auth-context';

// ─── Return-path safety ───────────────────────────────────────────────────────
export { isSafeReturnPath, readReturnPath } from './lib/return-path';

// ─── OIDC config helpers ──────────────────────────────────────────────────────
export {
  fetchOIDCStatus,
  postOIDCConfirm,
  fetchOIDCSaved,
} from './lib/oidc-config';
export type {
  OIDCState,
  OIDCProviderStatus,
  OIDCStatus,
  OIDCConfirmRequest,
  OIDCConfirmArgs,
  OIDCSavedConfig,
} from './lib/oidc-config';

// ─── OIDC provider helpers ────────────────────────────────────────────────────
export {
  fetchOIDCProvider,
  updateOIDCProvider,
  createOIDCProvider,
  revertOIDCProvider,
  PROVIDER_ID_PATTERN,
  WELL_KNOWN_HINTS,
  OIDC_JIT_MODES,
  OIDC_JIT_MODE_HELP,
  validateJitPolicy,
  testProviderURL,
} from './lib/oidc-provider';
export type {
  OIDCProviderView,
  OIDCJitMode,
  OIDCFieldSource,
  OIDCProviderWriteBody,
  OIDCProviderAuth,
  WellKnownHint,
} from './lib/oidc-provider';

// ─── Utilities ────────────────────────────────────────────────────────────────
export { cn } from './lib/utils';

// ─── Components ───────────────────────────────────────────────────────────────
export { ClientLayout } from './components/client-layout';
export type { ClientLayoutProps } from './components/client-layout';
export { RequireAuth } from './components/require-auth';
export { ProfileSwitcher, profileLabel } from './components/profile-switcher';
export type { ProfileSwitcherProps } from './components/profile-switcher';
export { ProfileLockNotice } from './components/profile-lock-notice';
export { ProfileRemedy } from './components/profile-remedy';
export type { ProfileRemedyProps } from './components/profile-remedy';
export { SelectProfilePage } from './components/select-profile-page';
export type { SelectProfilePageProps } from './components/select-profile-page';
export { InvitationsView } from './components/invitations-view';
export type { InvitationsViewProps } from './components/invitations-view';
export { ImpersonationBanner } from './components/impersonation-banner';
export { OidcCallbackPage } from './components/oidc-callback-page';
export type { OidcCallbackPageProps } from './components/oidc-callback-page';
export { SidebarNav } from './components/sidebar-nav';
export type { SidebarNavProps } from './components/sidebar-nav';
export { ErrorMessage } from './components/error-message';
export { LoginForm } from './components/login-form';
export type { LoginFormProps } from './components/login-form';
export { RegisterForm } from './components/register-form';
export type { RegisterFormProps } from './components/register-form';
export { AuthPage } from './components/auth-page';
export type { AuthPageProps, AuthMode } from './components/auth-page';
export { EmailCodePage } from './components/email-code-page';
export type { EmailCodePageProps } from './components/email-code-page';
export { ForgotPasswordPage } from './components/forgot-password-page';
export type { ForgotPasswordPageProps } from './components/forgot-password-page';
export { ResetPasswordPage } from './components/reset-password-page';
export type { ResetPasswordPageProps } from './components/reset-password-page';
export { VerifyEmailPage } from './components/verify-email-page';
export type { VerifyEmailPageProps } from './components/verify-email-page';
export { OidcConfigPage } from './components/oidc-config-page';
export type { OidcConfigPageProps } from './components/oidc-config-page';
export { OidcSetupGate } from './components/oidc-setup-gate';
export type { OidcSetupGateProps } from './components/oidc-setup-gate';
export { BootstrapPage } from './components/bootstrap-page';
export type { BootstrapPageProps } from './components/bootstrap-page';
export { AuthorizePage } from './components/authorize-page';
export type { AuthorizePageProps } from './components/authorize-page';
export { AuthCallbackPage } from './components/auth-callback-page';
export type { AuthCallbackPageProps } from './components/auth-callback-page';

// ─── Account self-service panels ──────────────────────────────────────────────
export { StepUpDialog } from './components/step-up-dialog';
export type { StepUpDialogProps } from './components/step-up-dialog';
export { CredentialsPanel } from './components/credentials-panel';
export type { CredentialsPanelProps } from './components/credentials-panel';
export { IdentifiersPanel } from './components/identifiers-panel';
export type { IdentifiersPanelProps } from './components/identifiers-panel';
export { SessionsPanel } from './components/sessions-panel';
export type { SessionsPanelProps } from './components/sessions-panel';
export { GuestUpgradeForm } from './components/guest-upgrade-form';
export type { GuestUpgradeFormProps } from './components/guest-upgrade-form';

// ─── Standard frontend routes ─────────────────────────────────────────────────
export { USERS_GUI_ROUTES } from './lib/routes';
export type { UsersGuiRoutes } from './lib/routes';
export { usersGuiPages } from './lib/pages';
export type { UsersGuiPage, UsersGuiPageKind } from './lib/pages';
export type { AuthorizeQuery } from './lib/authorize-request';

// ─── UI primitives ────────────────────────────────────────────────────────────
export { Dialog, DialogClose, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogOverlay, DialogPortal, DialogTitle, DialogTrigger } from './components/ui/dialog';
export { Switch } from './components/ui/switch';
export { Table, TableHeader, TableBody, TableRow, TableHead, TableCell } from './components/ui/table';
export { Separator } from './components/ui/separator';

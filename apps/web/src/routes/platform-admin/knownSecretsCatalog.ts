import type { SecretInfoDetails } from '../../components/ui';

export type KnownSecretCategory =
  | 'Authentication & OIDC'
  | 'AI & Bifrost Routing'
  | 'Cloud Stealth Browsers'
  | 'Companions & Sandboxes'
  | 'Push, Billing & Mail'
  | 'Core Infrastructure';

export const KNOWN_SECRET_CATEGORIES: readonly KnownSecretCategory[] = [
  'Authentication & OIDC',
  'AI & Bifrost Routing',
  'Cloud Stealth Browsers',
  'Companions & Sandboxes',
  'Push, Billing & Mail',
  'Core Infrastructure',
];

export interface KnownSecretEntry extends SecretInfoDetails {
  readonly key: string;
  readonly category: KnownSecretCategory;
  readonly provider: string;
  readonly service: string;
  readonly vaultSecretName?: string;
  readonly aliases?: readonly string[];
}

export const KNOWN_PLATFORM_SECRETS: readonly KnownSecretEntry[] = [
  // Authentication & OIDC
  {
    key: 'HUGO_GOOGLE_OIDC_CLIENT_ID',
    secretKey: 'HUGO_GOOGLE_OIDC_CLIENT_ID',
    category: 'Authentication & OIDC',
    provider: 'google_oidc',
    service: 'hugo-cloud',
    gsmSecretId: 'hugo-google-oidc-client-id',
    summary:
      'Google OAuth 2.0 Web Application Client ID used for "Continue with Google" SSO sign-in and Google JIT account provisioning.',
    consumers: ['hugo-cloud-api'],
    requirement: 'Optional in cloud (required to enable Google SSO)',
    howToObtain:
      'Create an OAuth 2.0 Web Client in Google Cloud Console (APIs & Services > Credentials) with authorized redirect URI https://<your-site-domain>/api/v1/auth/sso/callback. Saving here takes effect at runtime without restart.',
  },
  {
    key: 'HUGO_GOOGLE_OIDC_CLIENT_SECRET',
    secretKey: 'HUGO_GOOGLE_OIDC_CLIENT_SECRET',
    category: 'Authentication & OIDC',
    provider: 'google_oidc',
    service: 'hugo-cloud',
    gsmSecretId: 'hugo-google-oidc-client-secret',
    summary:
      'Google OAuth 2.0 confidential Client Secret paired with HUGO_GOOGLE_OIDC_CLIENT_ID to exchange authorization codes during "Continue with Google" SSO.',
    consumers: ['hugo-cloud-api'],
    requirement: 'Optional in cloud (required to enable Google SSO)',
    howToObtain:
      'Copy the Client Secret from your OAuth 2.0 Web Client in Google Cloud Console (APIs & Services > Credentials, callback /api/v1/auth/sso/callback). Storing or rotating here takes effect immediately at runtime, or update GSM secret hugo-google-oidc-client-secret.',
  },
  {
    key: 'HUGO_BOOTSTRAP_ADMIN_PASSWORD',
    secretKey: 'HUGO_BOOTSTRAP_ADMIN_PASSWORD',
    category: 'Authentication & OIDC',
    provider: 'auth',
    service: 'hugo-cloud',
    gsmSecretId: 'hugo-bootstrap-admin-password',
    summary:
      'Initial bootstrap password for the first-party admin account in deployments where local or bootstrap admin authentication is enabled. Standard SSO-only cloud deployments leave this unset.',
    consumers: ['hugo-cloud-api'],
    requirement: 'Optional in cloud (not used in SSO-only deployments)',
    howToObtain:
      'Generate a high-entropy passphrase (32+ characters) when bootstrapping a first-party admin account, and rotate immediately after initial operator setup.',
  },

  // AI & Bifrost Routing
  {
    key: 'GEMINI_API_KEY',
    secretKey: 'GEMINI_API_KEY',
    category: 'AI & Bifrost Routing',
    provider: 'google_ai_studio',
    service: 'bifrost',
    vaultSecretName: 'bifrost/google_ai_studio/api_key',
    aliases: ['bifrost/google_ai_studio/api_key'],
    gsmSecretId: 'hugo-gemini-api-key',
    summary:
      'Google AI Studio API key used for Gemini inference only when GOOGLE_GEMINI_BACKEND_MODE is set to google_ai_studio. On GCP, Vertex AI Application Default Credentials (google_vertex) is the default and does not require an API key.',
    consumers: ['hugo-bifrost', 'hugo-cloud-api'],
    requirement: 'Optional in cloud (not required in default google_vertex ADC mode)',
    howToObtain:
      'Create or rotate an API key in Google AI Studio (aistudio.google.com/apikey) and save it here or from S43 Platform Bifrost (stored under bifrost/google_ai_studio/api_key).',
  },
  {
    key: 'XAI_API_KEY',
    secretKey: 'XAI_API_KEY',
    category: 'AI & Bifrost Routing',
    provider: 'xai',
    service: 'bifrost',
    vaultSecretName: 'bifrost/xai/api_key',
    aliases: ['bifrost/xai/api_key'],
    gsmSecretId: 'hugo-xai-api-key',
    summary:
      'Upstream xAI Grok API key used by the platform Bifrost router to serve hosted cloud:xai/* models.',
    consumers: ['hugo-bifrost', 'hugo-cloud-api'],
    requirement: 'Optional in cloud (required to serve platform-hosted Grok models)',
    howToObtain:
      'Create or rotate an API key in the xAI Console (console.x.ai) and save it here or from S43 Platform Bifrost (stored under bifrost/xai/api_key).',
  },
  {
    key: 'BIFROST_ADMIN_KEY',
    secretKey: 'BIFROST_ADMIN_KEY',
    category: 'AI & Bifrost Routing',
    provider: 'bifrost',
    service: 'bifrost',
    gsmSecretId: 'hugo-bifrost-admin-key',
    summary:
      'Internal Bifrost gateway admin API key authenticating control-plane requests for virtual-key lifecycle, provider reloads, and budget governance.',
    consumers: ['hugo-bifrost', 'hugo-cloud-api'],
    requirement: 'Required in cloud',
    howToObtain:
      'Generate a random 32-byte hex secret (64 lowercase hex chars), update GSM secret hugo-bifrost-admin-key (or set here), and roll hugo-bifrost and hugo-cloud-api.',
  },

  // Cloud Stealth Browsers
  {
    key: 'BROWSERBASE_API_KEY',
    secretKey: 'BROWSERBASE_API_KEY',
    category: 'Cloud Stealth Browsers',
    provider: 'browserbase',
    service: 'hugo-cloud',
    gsmSecretId: 'hugo-browserbase-api-key',
    summary:
      'Platform-managed Browserbase API key enabling Tier 3 managed cloud stealth browser MCP sessions for bots without tenant BYOK browser keys.',
    consumers: ['hugo-cloud-api', 'hugo-cloud-worker'],
    requirement: 'Optional in cloud',
    howToObtain:
      'Generate or rotate an API key from your Browserbase dashboard (browserbase.com/settings) and pair it with BROWSERBASE_PROJECT_ID.',
  },
  {
    key: 'BROWSERBASE_PROJECT_ID',
    secretKey: 'BROWSERBASE_PROJECT_ID',
    category: 'Cloud Stealth Browsers',
    provider: 'browserbase',
    service: 'hugo-cloud',
    gsmSecretId: 'hugo-browserbase-project-id',
    summary:
      'Default Browserbase project identifier paired with platform-managed BROWSERBASE_API_KEY for Tier 3 cloud stealth browser sessions.',
    consumers: ['hugo-cloud-api', 'hugo-cloud-worker'],
    requirement: 'Optional in cloud (required when BROWSERBASE_API_KEY is configured)',
    howToObtain:
      'Copy the Project ID from your Browserbase project settings (browserbase.com/settings) and save it here or in GSM secret hugo-browserbase-project-id.',
  },
  {
    key: 'KERNEL_API_KEY',
    secretKey: 'KERNEL_API_KEY',
    category: 'Cloud Stealth Browsers',
    provider: 'kernel',
    service: 'hugo-cloud',
    gsmSecretId: 'hugo-kernel-api-key',
    summary:
      'Platform-managed Kernel MCP API key enabling Tier 3 managed cloud stealth browser sessions via Kernel.',
    consumers: ['hugo-cloud-api', 'hugo-cloud-worker'],
    requirement: 'Optional in cloud',
    howToObtain:
      'Create or rotate an API key in your Kernel account settings and store it here or in GSM secret hugo-kernel-api-key.',
  },

  // Companions & Sandboxes
  {
    key: 'FLY_API_TOKEN',
    secretKey: 'FLY_API_TOKEN',
    category: 'Companions & Sandboxes',
    provider: 'fly',
    service: 'hugo-cloud',
    gsmSecretId: 'hugo-fly-api-token',
    summary:
      'Fly.io Machines API token used to provision, start, stop, and tear down remote cloud companion VMs.',
    consumers: ['hugo-cloud-api', 'hugo-cloud-worker'],
    requirement: 'Required in staging and prod (optional in dev/ci)',
    howToObtain:
      'Mint an org or app deploy token via "fly tokens create org" or the Fly.io dashboard, then update here or in GSM secret hugo-fly-api-token.',
  },
  {
    key: 'E2B_API_KEY',
    secretKey: 'E2B_API_KEY',
    category: 'Companions & Sandboxes',
    provider: 'e2b',
    service: 'hugo-cloud',
    gsmSecretId: 'hugo-e2b-api-key',
    summary:
      'E2B sandbox API key used to launch isolated cloud companion sandboxes for remote code and tool execution.',
    consumers: ['hugo-cloud-api', 'hugo-cloud-worker'],
    requirement: 'Required in staging and prod (optional in dev/ci)',
    howToObtain:
      'Create or rotate an API key in the E2B Dashboard (e2b.dev/dashboard) and save it here or in GSM secret hugo-e2b-api-key.',
  },

  // Push, Billing & Mail
  {
    key: 'APNS_KEY',
    secretKey: 'APNS_KEY',
    category: 'Push, Billing & Mail',
    provider: 'apns',
    service: 'hugo-cloud',
    gsmSecretId: 'hugo-apns-key',
    summary:
      'Apple Push Notification service (.p8) signing key used to deliver human-attended iOS and macOS push notifications and approval alerts.',
    consumers: ['hugo-cloud-api', 'hugo-cloud-worker'],
    requirement: 'Required in staging and prod (optional in dev/ci)',
    howToObtain:
      'Create an APNs Auth Key (.p8) in Apple Developer Portal (Certificates, Identifiers & Profiles > Keys) and store the key contents here or in GSM secret hugo-apns-key.',
  },
  {
    key: 'FCM_CREDENTIALS',
    secretKey: 'FCM_CREDENTIALS',
    category: 'Push, Billing & Mail',
    provider: 'fcm',
    service: 'hugo-cloud',
    gsmSecretId: 'hugo-fcm-credentials',
    summary:
      'Firebase Cloud Messaging service account JSON credentials used to deliver human-attended Android push notifications.',
    consumers: ['hugo-cloud-api', 'hugo-cloud-worker'],
    requirement: 'Required in staging and prod (optional in dev/ci)',
    howToObtain:
      'Generate a Firebase Admin SDK service account JSON key in Firebase Console (Project Settings > Service Accounts) and update here or in GSM secret hugo-fcm-credentials.',
  },
  {
    key: 'WEBPUSH_VAPID_PRIVATE',
    secretKey: 'WEBPUSH_VAPID_PRIVATE',
    category: 'Push, Billing & Mail',
    provider: 'webpush',
    service: 'hugo-cloud',
    gsmSecretId: 'hugo-webpush-vapid-private',
    summary:
      'VAPID private key signing Web Push notifications delivered to subscribed desktop and mobile browsers.',
    consumers: ['hugo-cloud-api', 'hugo-cloud-worker'],
    requirement: 'Required in staging and prod (optional in dev/ci)',
    howToObtain:
      'Generate an ECDSA P-256 VAPID keypair (for example via "npx web-push generate-vapid-keys"), update GSM secret hugo-webpush-vapid-private, and publish the matching public key.',
  },
  {
    key: 'BILLING_WEBHOOK_SECRET',
    secretKey: 'BILLING_WEBHOOK_SECRET',
    category: 'Push, Billing & Mail',
    provider: 'billing',
    service: 'hugo-cloud',
    gsmSecretId: 'hugo-billing-webhook-secret',
    summary:
      'HMAC signing secret verifying authenticity of inbound billing and subscription provider webhooks before applying credit ledger mutations.',
    consumers: ['hugo-cloud-api'],
    requirement: 'Required in cloud',
    howToObtain:
      'Copy the endpoint webhook signing secret from your billing provider (such as Stripe Webhooks) and update here or in GSM secret hugo-billing-webhook-secret.',
  },
  {
    key: 'MAIL_INBOUND_SECRET',
    secretKey: 'MAIL_INBOUND_SECRET',
    category: 'Push, Billing & Mail',
    provider: 'mail',
    service: 'hugo-cloud',
    gsmSecretId: 'hugo-mail-inbound-secret',
    summary:
      'Signature verification secret authenticating inbound e-mail webhook deliveries before routing messages to bots or scoped OTP matchers.',
    consumers: ['hugo-cloud-api'],
    requirement: 'Required in cloud',
    howToObtain:
      'Copy the inbound webhook signing key from your e-mail gateway (Postmark, SendGrid, or Mailgun) or generate a 32-byte hex secret and update GSM secret hugo-mail-inbound-secret.',
  },

  // Core Infrastructure
  {
    key: 'HUGO_DIRECTORY_SIGNING_KEY',
    secretKey: 'HUGO_DIRECTORY_SIGNING_KEY',
    category: 'Core Infrastructure',
    provider: 'discovery',
    service: 'hugo-cloud',
    gsmSecretId: 'hugo-directory-signing-key',
    summary:
      'Ed25519 private signing seed used to sign the Cloud Known Connectors Directory feed verified by clients with HUGO_DIRECTORY_VERIFY_PUBKEY.',
    consumers: ['hugo-cloud-api', 'hugo-cloud-worker'],
    requirement: 'Optional in cloud (required when publishing a signed connector directory)',
    howToObtain:
      'Generate a 32-byte Ed25519 seed (64 lowercase hex chars), store in GSM secret hugo-directory-signing-key or here, and publish the matching public key in HUGO_DIRECTORY_VERIFY_PUBKEY.',
  },
  {
    key: 'SESSION_SIGNING_KEY',
    secretKey: 'SESSION_SIGNING_KEY',
    category: 'Core Infrastructure',
    provider: 'auth',
    service: 'hugo-cloud',
    gsmSecretId: 'hugo-session-signing-key',
    summary:
      '32-byte Ed25519 private signing seed minting 15-minute EdDSA session access JWTs and account chooser tickets across API and WebSocket hubs.',
    consumers: ['hugo-cloud-api', 'hugo-cloud-hub'],
    requirement: 'Required in cloud',
    howToObtain:
      'Generate a 32-byte Ed25519 seed (64 lowercase hex chars) via scripts/secrets/bootstrap.sh or "openssl rand -hex 32", update GSM secret hugo-session-signing-key, and roll hugo-cloud-api and hugo-cloud-hub.',
  },
  {
    key: 'DATABASE_URL',
    secretKey: 'DATABASE_URL',
    category: 'Core Infrastructure',
    provider: 'postgres',
    service: 'hugo-cloud',
    gsmSecretId: 'hugo-database-url',
    summary:
      'Primary PostgreSQL connection URI (Cloud SQL in cloud deployments) backing core state, audit chains, and platform configuration.',
    consumers: ['hugo-cloud-api', 'hugo-cloud-scheduler', 'hugo-cloud-worker'],
    requirement: 'Required in cloud',
    howToObtain:
      'Provisioned by Terraform Cloud SQL module into GSM secret hugo-database-url. Rotate the Cloud SQL user password, publish a new secret version, and roll cloud workloads.',
  },
  {
    key: 'REDIS_URL',
    secretKey: 'REDIS_URL',
    category: 'Core Infrastructure',
    provider: 'redis',
    service: 'hugo-cloud',
    gsmSecretId: 'hugo-redis-url',
    summary:
      'Primary Redis connection URI (Memorystore in cloud deployments) powering pub/sub hubs, rate limits, idempotency keys, and staged inference caches.',
    consumers: ['hugo-cloud-api', 'hugo-cloud-hub', 'hugo-cloud-scheduler', 'hugo-cloud-worker'],
    requirement: 'Required in cloud',
    howToObtain:
      'Provisioned by Terraform Memorystore module into GSM secret hugo-redis-url. Rotate the Redis AUTH string, publish a new secret version, and roll cloud workloads.',
  },
];

export function canonicalVaultSecretName(entry: KnownSecretEntry): string {
  return entry.vaultSecretName ?? entry.key;
}

export function findKnownPlatformSecret(name: string): KnownSecretEntry | undefined {
  const trimmed = name.trim();
  if (!trimmed) {
    return undefined;
  }
  const lower = trimmed.toLowerCase();
  return KNOWN_PLATFORM_SECRETS.find(
    (entry) =>
      entry.key.toLowerCase() === lower ||
      entry.vaultSecretName?.toLowerCase() === lower ||
      (entry.aliases ?? []).some((alias) => alias.toLowerCase() === lower),
  );
}

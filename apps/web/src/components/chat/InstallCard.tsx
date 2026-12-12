import type { PluginInstalledData } from '@hugo/api-client-ts';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
  StatusPill,
} from '../ui';
import { useCardAction, type CardActionResult } from './cardAction';

export interface InstallCardPlugin extends PluginInstalledData {
  permissions: string[];
  description?: string;
}

export interface InstallConsentAnswer {
  name: string;
  version: string;
  digest: string;
  consent: boolean;
}

export interface InstallCardProps {
  plugin: InstallCardPlugin;
  onConsent: (answer: InstallConsentAnswer) => CardActionResult | Promise<CardActionResult>;
  onDecline?: (answer: InstallConsentAnswer) => CardActionResult | Promise<CardActionResult>;
  canInstall?: boolean;
}

export function InstallCard({
  plugin,
  onConsent,
  onDecline,
  canInstall = true,
}: InstallCardProps) {
  const { submitting, outcome, error, disabled, run } = useCardAction<'installed' | 'declined'>();
  const actionDisabled = disabled || !canInstall;

  const signed = plugin.signature_ok === true;

  return (
    <Card data-testid="install-card" data-plugin-name={plugin.name}>
      <CardHeader>
        <div>
          <CardTitle>
            Install {plugin.name}@{plugin.version}
          </CardTitle>
          <CardDescription>
            {plugin.description ?? `Published by ${plugin.publisher ?? 'unknown publisher'}`}
          </CardDescription>
        </div>
        <StatusPill
          tone={
            outcome === 'installed'
              ? 'ok'
              : outcome === 'declined'
                ? 'idle'
                : signed
                  ? 'ok'
                  : 'warn'
          }
          label={
            outcome === 'installed'
              ? 'Installed'
              : outcome === 'declined'
                ? 'Declined'
                : signed
                  ? 'Signature verified'
                  : 'Unverified signature'
          }
        />
      </CardHeader>

      <CardContent>
        <div>
          <div
            className="mb-1 font-medium"
            style={{
              color: 'var(--hugo-ink-secondary)',
              fontSize: 'var(--hugo-type-caption-size)',
            }}
          >
            Requested permissions
          </div>
          {plugin.permissions.length === 0 ? (
            <p className="m-0" style={{ color: 'var(--hugo-ink-muted)' }}>
              No extra permissions requested.
            </p>
          ) : (
            <ul className="m-0 list-disc pl-5 space-y-1">
              {plugin.permissions.map((perm) => (
                <li key={perm} style={{ color: 'var(--hugo-ink-primary)' }}>
                  <code style={{ color: 'var(--hugo-ink-code)' }}>{perm}</code>
                </li>
              ))}
            </ul>
          )}
        </div>

        {error !== null && (
          <div
            data-testid="card-error"
            role="alert"
            className="border px-3 py-2"
            style={{
              backgroundColor: 'var(--hugo-status-error-surface)',
              borderColor: 'var(--hugo-status-error)',
              color: 'var(--hugo-status-error)',
              borderRadius: 'var(--hugo-radius-sm)',
              fontSize: 'var(--hugo-type-caption-size)',
            }}
          >
            {error.message}
          </div>
        )}
      </CardContent>

      <CardFooter>
        <Button
          data-testid="install-consent"
          variant="primary"
          disabled={actionDisabled}
          onClick={() => {
            void run('installed', () =>
              onConsent({
                name: plugin.name,
                version: plugin.version,
                digest: plugin.digest,
                consent: true,
              }),
            );
          }}
        >
          {submitting ? 'Installing…' : 'Approve & install'}
        </Button>
        {onDecline !== undefined && (
          <Button
            data-testid="install-decline"
            variant="danger"
            disabled={actionDisabled}
            onClick={() => {
              void run('declined', () =>
                onDecline({
                  name: plugin.name,
                  version: plugin.version,
                  digest: plugin.digest,
                  consent: false,
                }),
              );
            }}
          >
            Decline
          </Button>
        )}
      </CardFooter>
    </Card>
  );
}

import { useEffect, useId, useRef, useState } from 'react';

export interface SecretInfoDetails {
  readonly secretKey: string;
  readonly summary: string;
  readonly consumers: readonly string[];
  readonly requirement: string;
  readonly howToObtain: string;
  readonly gsmSecretId?: string;
  readonly vaultSecretName?: string;
}

export interface SecretInfoPopoverProps {
  readonly info: SecretInfoDetails;
  readonly triggerTestId?: string;
  readonly popoverTestId?: string;
  readonly ariaLabel?: string;
}

export function SecretInfoPopover({
  info,
  triggerTestId,
  popoverTestId,
  ariaLabel,
}: SecretInfoPopoverProps) {
  const [open, setOpen] = useState(false);
  const containerRef = useRef<HTMLDivElement | null>(null);
  const triggerRef = useRef<HTMLButtonElement | null>(null);
  const popoverId = useId();

  useEffect(() => {
    if (!open) {
      return;
    }
    const handlePointerDown = (event: MouseEvent) => {
      const target = event.target as Node | null;
      if (containerRef.current && target && !containerRef.current.contains(target)) {
        setOpen(false);
      }
    };
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault();
        event.stopPropagation();
        setOpen(false);
        triggerRef.current?.focus();
      }
    };
    document.addEventListener('mousedown', handlePointerDown);
    document.addEventListener('keydown', handleKeyDown, true);
    return () => {
      document.removeEventListener('mousedown', handlePointerDown);
      document.removeEventListener('keydown', handleKeyDown, true);
    };
  }, [open]);

  const resolvedTriggerTestId = triggerTestId ?? `secret-info-trigger-${info.secretKey}`;
  const resolvedPopoverTestId = popoverTestId ?? `secret-info-popover-${info.secretKey}`;
  const resolvedAriaLabel = ariaLabel ?? `About ${info.secretKey}`;

  return (
    <div ref={containerRef} className="relative inline-flex items-center">
      <button
        ref={triggerRef}
        type="button"
        data-icon-only="true"
        aria-label={resolvedAriaLabel}
        aria-expanded={open}
        aria-controls={open ? popoverId : undefined}
        data-testid={resolvedTriggerTestId}
        onClick={() => setOpen((prev) => !prev)}
        className="hugo-focus-ring inline-flex h-5 w-5 shrink-0 cursor-pointer items-center justify-center rounded-full border p-0 text-[11px] font-semibold leading-none transition-colors"
        style={{
          borderColor: open ? 'var(--hugo-accent-primary)' : 'var(--hugo-fill-border-strong)',
          backgroundColor: open ? 'var(--hugo-accent-subtle)' : 'var(--hugo-fill-subtle)',
          color: open ? 'var(--hugo-accent-primary)' : 'var(--hugo-ink-secondary)',
        }}
      >
        <span aria-hidden="true">i</span>
      </button>

      {open && (
        <div
          id={popoverId}
          role="region"
          aria-label={`Details for ${info.secretKey}`}
          data-testid={resolvedPopoverTestId}
          className="absolute left-0 top-7 z-30 w-80 max-w-[calc(100vw-2rem)] border p-3 text-left text-xs shadow-lg"
          style={{
            borderColor: 'var(--hugo-fill-border-strong)',
            backgroundColor: 'var(--hugo-surface-panel)',
            color: 'var(--hugo-ink-primary)',
            borderRadius: 'var(--hugo-radius-md)',
          }}
        >
          <div className="flex items-start justify-between gap-2">
            <div className="font-mono text-xs font-semibold break-all">{info.secretKey}</div>
            <button
              type="button"
              aria-label={`Close info for ${info.secretKey}`}
              onClick={() => {
                setOpen(false);
                triggerRef.current?.focus();
              }}
              className="hugo-focus-ring shrink-0 cursor-pointer border px-2.5 py-1 text-[11px] font-medium"
              style={{
                borderColor: 'var(--hugo-fill-border)',
                borderRadius: 'var(--hugo-radius-sm)',
                color: 'var(--hugo-ink-secondary)',
              }}
            >
              Close
            </button>
          </div>

          <p className="m-0 mt-2 leading-relaxed" style={{ color: 'var(--hugo-ink-primary)' }}>
            {info.summary}
          </p>

          <dl className="m-0 mt-2.5 space-y-1.5 border-t pt-2" style={{ borderColor: 'var(--hugo-fill-border)' }}>
            <div>
              <dt className="font-semibold" style={{ color: 'var(--hugo-ink-secondary)' }}>
                Consuming services
              </dt>
              <dd className="m-0 mt-0.5 flex flex-wrap gap-1">
                {info.consumers.map((consumer) => (
                  <span
                    key={consumer}
                    className="border px-1.5 py-0.5 font-mono text-[11px]"
                    style={{
                      borderColor: 'var(--hugo-fill-border)',
                      backgroundColor: 'var(--hugo-fill-subtle)',
                      borderRadius: 'var(--hugo-radius-sm)',
                    }}
                  >
                    {consumer}
                  </span>
                ))}
              </dd>
            </div>

            <div>
              <dt className="font-semibold" style={{ color: 'var(--hugo-ink-secondary)' }}>
                Cloud requirement
              </dt>
              <dd className="m-0 mt-0.5">{info.requirement}</dd>
            </div>

            <div>
              <dt className="font-semibold" style={{ color: 'var(--hugo-ink-secondary)' }}>
                How to obtain or rotate
              </dt>
              <dd className="m-0 mt-0.5 leading-relaxed">{info.howToObtain}</dd>
            </div>

            {info.vaultSecretName !== undefined && (
              <div>
                <dt className="font-semibold" style={{ color: 'var(--hugo-ink-secondary)' }}>
                  KMS vault secret name
                </dt>
                <dd className="m-0 mt-0.5 font-mono text-[11px]">{info.vaultSecretName}</dd>
              </div>
            )}

            {info.gsmSecretId !== undefined && (
              <div>
                <dt className="font-semibold" style={{ color: 'var(--hugo-ink-secondary)' }}>
                  Secret Manager ID
                </dt>
                <dd className="m-0 mt-0.5 font-mono text-[11px]">{info.gsmSecretId}</dd>
              </div>
            )}
          </dl>
        </div>
      )}
    </div>
  );
}

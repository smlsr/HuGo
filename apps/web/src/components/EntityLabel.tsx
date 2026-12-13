import { useEffect, useId, useRef, useState, type CSSProperties, type KeyboardEvent, type MouseEvent } from 'react';
import { cn } from './ui/cn';

const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const ULID_RE = /^[0-9A-HJKMNP-TV-Z]{26}$/;
const HEX_ID_RE = /^[0-9a-f]{24,}$/i;
const PREFIXED_OPAQUE_RE =
  /^([a-z][a-z0-9]{1,7})_([0-9A-HJKMNP-TV-Z]{26}|[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|(?=[A-Za-z0-9]{8,}$)(?=.*\d)[A-Za-z0-9]{8,})$/i;

const PREFIX_LABELS: Record<string, string> = {
  acc: 'Account',
  acct: 'Account',
  adm: 'Admin',
  admin: 'Admin',
  asg: 'Assignment',
  att: 'Attachment',
  bot: 'Bot',
  ch: 'Channel',
  cmp: 'Companion',
  comp: 'Companion',
  conv: 'Conversation',
  cred: 'Credential',
  dev: 'Device',
  inv: 'Invoice',
  key: 'Key',
  mem: 'Member',
  node: 'Node',
  org: 'Organization',
  pol: 'Policy',
  prof: 'Profile',
  prov: 'Provider',
  rule: 'Rule',
  run: 'Run',
  sec: 'Secret',
  tr: 'Transfer',
  tsk: 'Task',
  user: 'User',
  usr: 'User',
};

export function isOpaqueEntityId(value: string): boolean {
  const trimmed = value.trim();
  if (!trimmed) {
    return false;
  }
  return (
    UUID_RE.test(trimmed) ||
    ULID_RE.test(trimmed) ||
    HEX_ID_RE.test(trimmed) ||
    PREFIXED_OPAQUE_RE.test(trimmed)
  );
}

export function formatFriendlyEntityFallback(id: string, fallbackLabel?: string): string {
  const cleanId = id.trim();
  const cleanFallback = fallbackLabel?.trim();
  if (!cleanId) {
    return cleanFallback || '—';
  }
  if (!isOpaqueEntityId(cleanId)) {
    return cleanId;
  }
  const prefixed = PREFIXED_OPAQUE_RE.exec(cleanId);
  if (prefixed) {
    const noun = cleanFallback || PREFIX_LABELS[prefixed[1].toLowerCase()] || 'Item';
    const suffix = prefixed[2].slice(-6);
    return `${noun} (…${suffix})`;
  }
  if (UUID_RE.test(cleanId)) {
    const noun = cleanFallback || 'Record';
    return `${noun} (${cleanId.slice(0, 8)}…)`;
  }
  if (ULID_RE.test(cleanId) || HEX_ID_RE.test(cleanId)) {
    const noun = cleanFallback || 'Record';
    return `${noun} (…${cleanId.slice(-6)})`;
  }
  return cleanFallback || cleanId;
}

export interface EntityLabelProps {
  id: string;
  displayName?: string | null;
  fallbackLabel?: string;
  monoId?: boolean;
  className?: string;
  testId?: string;
  /**
   * Render `<span role="button">` instead of `<button>` when nested inside
   * another interactive button or link row to preserve valid DOM nesting.
   */
  nested?: boolean;
}

export function EntityLabel({
  id,
  displayName,
  fallbackLabel,
  monoId = true,
  className,
  testId = 'entity-label',
  nested = false,
}: EntityLabelProps) {
  const [pinnedId, setPinnedId] = useState<string | null>(null);
  const [hovered, setHovered] = useState(false);
  const wrapRef = useRef<HTMLSpanElement>(null);
  const tooltipId = useId();

  const cleanId = id.trim();
  const pinned = pinnedId !== null && pinnedId === cleanId;
  const cleanDisplay = displayName?.trim() ?? '';
  const hasUsableDisplay =
    cleanDisplay.length > 0 && (cleanDisplay !== cleanId || !isOpaqueEntityId(cleanId));
  const resolvedLabel = hasUsableDisplay
    ? cleanDisplay
    : formatFriendlyEntityFallback(cleanId, fallbackLabel);

  useEffect(() => {
    if (!pinned) {
      return;
    }

    const handleOutside = (event: Event) => {
      const target = event.target;
      if (wrapRef.current && target instanceof Node && !wrapRef.current.contains(target)) {
        setPinnedId(null);
      }
    };

    const handleKeyDown = (event: globalThis.KeyboardEvent) => {
      if (event.key === 'Escape') {
        setPinnedId(null);
      }
    };

    document.addEventListener('pointerdown', handleOutside, true);
    document.addEventListener('mousedown', handleOutside, true);
    document.addEventListener('keydown', handleKeyDown);
    return () => {
      document.removeEventListener('pointerdown', handleOutside, true);
      document.removeEventListener('mousedown', handleOutside, true);
      document.removeEventListener('keydown', handleKeyDown);
    };
  }, [pinned]);

  if (!cleanId) {
    return (
      <span data-testid={testId} data-entity-id="" className={className}>
        {resolvedLabel}
      </span>
    );
  }

  const handleToggle = (event: MouseEvent<HTMLElement>) => {
    event.stopPropagation();
    if (nested) {
      event.preventDefault();
    }
    setPinnedId((prev) => (prev === cleanId ? null : cleanId));
  };

  const handleKeyToggle = (event: KeyboardEvent<HTMLElement>) => {
    if (event.key === 'Enter' || event.key === ' ') {
      event.preventDefault();
      event.stopPropagation();
      setPinnedId((prev) => (prev === cleanId ? null : cleanId));
    }
  };

  const titleText = pinned
    ? `${resolvedLabel} — click to show name`
    : `ID: ${cleanId} — click to pin`;

  const triggerStyle: CSSProperties = pinned
    ? {
        fontFamily: monoId ? 'var(--hugo-type-font-mono)' : undefined,
        backgroundColor: 'var(--hugo-fill-muted)',
        color: 'var(--hugo-ink-code)',
        borderColor: 'var(--hugo-fill-border-strong)',
        borderRadius: 'var(--hugo-radius-pill)',
        paddingLeft: 'var(--hugo-pill-padding-x, 12px)',
        paddingRight: 'var(--hugo-pill-padding-x, 12px)',
        paddingTop: '3px',
        paddingBottom: '3px',
        lineHeight: 1.35,
        boxSizing: 'border-box',
      }
    : {
        color: 'inherit',
        borderRadius: 'var(--hugo-radius-sm)',
        paddingLeft: '4px',
        paddingRight: '4px',
        paddingTop: '1px',
        paddingBottom: '1px',
        textDecorationLine: 'underline',
        textDecorationStyle: 'dotted',
        textUnderlineOffset: '3px',
        textDecorationColor: 'var(--hugo-fill-border-strong)',
      };

  const showTooltip = hovered && !pinned;

  const sharedProps = {
    'data-testid': testId,
    'data-entity-id': cleanId,
    'data-id-pinned': pinned ? 'true' : 'false',
    'data-entity-label-trigger': 'true',
    'aria-pressed': pinned,
    'aria-describedby': showTooltip ? tooltipId : undefined,
    title: titleText,
    onClick: handleToggle,
    onMouseEnter: () => setHovered(true),
    onMouseLeave: () => setHovered(false),
    onFocus: () => setHovered(true),
    onBlur: () => setHovered(false),
    className: cn(
      'hugo-entity-label hugo-focus-ring hugo-transition inline-flex max-w-full cursor-pointer items-center border bg-transparent text-left align-baseline',
      pinned ? 'border text-xs font-medium' : 'border-transparent',
      className,
    ),
    style: triggerStyle,
  };

  return (
    <span ref={wrapRef} className="relative inline-flex max-w-full items-center align-baseline">
      {nested ? (
        <span role="button" tabIndex={0} onKeyDown={handleKeyToggle} {...sharedProps}>
          {pinned ? cleanId : resolvedLabel}
        </span>
      ) : (
        <button type="button" {...sharedProps}>
          {pinned ? cleanId : resolvedLabel}
        </button>
      )}
      {showTooltip && (
        <span
          id={tooltipId}
          role="tooltip"
          data-testid={`${testId}-tooltip`}
          className="pointer-events-none absolute bottom-full left-0 z-50 mb-1.5 whitespace-nowrap border font-mono text-xs shadow-md"
          style={{
            backgroundColor: 'var(--hugo-surface-elevated)',
            color: 'var(--hugo-ink-primary)',
            borderColor: 'var(--hugo-fill-border-strong)',
            borderRadius: 'var(--hugo-radius-pill)',
            paddingLeft: 'var(--hugo-pill-padding-x, 12px)',
            paddingRight: 'var(--hugo-pill-padding-x, 12px)',
            paddingTop: '4px',
            paddingBottom: '4px',
            lineHeight: 1.35,
          }}
        >
          ID: {cleanId}
        </span>
      )}
    </span>
  );
}

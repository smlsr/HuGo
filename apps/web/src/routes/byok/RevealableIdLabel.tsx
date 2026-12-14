import { useEffect, useRef, useState, type CSSProperties } from 'react';

/**
 * Oval input / select padding ensuring >= 14px horizontal padding so text never
 * crowds the curved left/right edges of rounded-full inputs.
 */
export const OVAL_INPUT_STYLE: CSSProperties = {
  paddingLeft: '16px',
  paddingRight: '16px',
  borderRadius: '9999px',
};

/**
 * Status / tier pill padding ensuring 10px-12px horizontal padding so labels
 * stay comfortably clear of the oval border.
 */
export const PILL_PADDING_STYLE: CSSProperties = {
  paddingLeft: '12px',
  paddingRight: '12px',
  paddingTop: '3px',
  paddingBottom: '3px',
  borderRadius: '9999px',
};

export interface RevealableIdLabelProps {
  /** Human-readable display name shown by default (e.g. model name, provider name, Org name). */
  readonly label: string;
  /** Canonical record identifier (ULID, model_ref, provider key) revealed on hover/click. */
  readonly id: string;
  /** Optional secondary subtitle displayed beside the label when not toggled to ID view. */
  readonly subtitle?: string;
  /** Optional test id for deterministic user-event testing. */
  readonly testId?: string;
  readonly className?: string;
}

/**
 * Displays a human-readable label by default while keeping `id` as the record key:
 * - Hover exposes `ID: <id>` via native title tooltip and hover state.
 * - Click toggles between the display name and `ID: <id>`.
 * - Clicking again, clicking anywhere outside, or pressing Escape reverts to the display name.
 */
export function RevealableIdLabel({
  label,
  id,
  subtitle,
  testId,
  className = '',
}: RevealableIdLabelProps) {
  const [showId, setShowId] = useState(false);
  const [hovered, setHovered] = useState(false);
  const containerRef = useRef<HTMLSpanElement | null>(null);

  useEffect(() => {
    if (!showId) {
      return;
    }
    const handlePointerDown = (event: MouseEvent | TouchEvent) => {
      const target = event.target as Node | null;
      if (containerRef.current && target && !containerRef.current.contains(target)) {
        setShowId(false);
      }
    };
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        setShowId(false);
      }
    };
    document.addEventListener('mousedown', handlePointerDown);
    document.addEventListener('touchstart', handlePointerDown);
    document.addEventListener('keydown', handleKeyDown);
    return () => {
      document.removeEventListener('mousedown', handlePointerDown);
      document.removeEventListener('touchstart', handlePointerDown);
      document.removeEventListener('keydown', handleKeyDown);
    };
  }, [showId]);

  const safeId = id ?? '';
  const displayLabel = (label ?? '').trim() || safeId;
  const idTooltip = `ID: ${safeId}`;

  return (
    <span ref={containerRef} className={`relative inline-flex items-center gap-1.5 ${className}`}>
      <button
        type="button"
        data-testid={testId}
        data-record-id={id}
        data-showing-id={showId ? 'true' : 'false'}
        aria-pressed={showId}
        title={idTooltip}
        onMouseEnter={() => setHovered(true)}
        onMouseLeave={() => setHovered(false)}
        onClick={(event) => {
          event.stopPropagation();
          setShowId((prev) => !prev);
        }}
        className="inline-flex cursor-pointer items-center gap-1.5 border-0 bg-transparent p-0 text-left font-medium transition-colors"
        style={{
          color: showId ? 'var(--hugo-accent, #0f766e)' : 'inherit',
          fontFamily: showId ? 'var(--hugo-font-mono, ui-monospace, monospace)' : 'inherit',
        }}
      >
        <span>{showId ? idTooltip : displayLabel}</span>
        {!showId && subtitle ? (
          <span className="text-xs font-normal" style={{ color: 'var(--hugo-ink-secondary)' }}>
            {subtitle}
          </span>
        ) : null}
      </button>
      {hovered && !showId ? (
        <span
          role="tooltip"
          data-testid={testId ? `${testId}-hover-id` : undefined}
          className="pointer-events-none absolute left-0 top-full z-20 mt-1 whitespace-nowrap font-mono text-[11px] shadow-md"
          style={{
            ...PILL_PADDING_STYLE,
            background: 'var(--hugo-surface-elevated, #1e293b)',
            color: 'var(--hugo-ink-primary, #f8fafc)',
            border: '1px solid var(--hugo-border-subtle, #334155)',
          }}
        >
          {idTooltip}
        </span>
      ) : null}
    </span>
  );
}

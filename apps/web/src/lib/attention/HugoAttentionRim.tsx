import { useId, type CSSProperties, type ReactNode } from 'react';
import {
  HUGO_MARK_BODY_PATH,
  HUGO_MARK_RIBBON_PATH,
  HUGO_MARK_RIGHT_LEG_PATH,
  usePrefersReducedMotion,
} from './favicon';
import {
  computeAttentionState,
  formatAttentionBadge,
  type AttentionSignals,
  type AttentionSnapshot,
  type AttentionTarget,
} from './state';
import {
  resolveAttentionVisuals,
  type AttentionThemeMode,
} from './tokens';

export interface HugoAttentionRimProps {
  /** Precomputed snapshot from `computeAttentionState` (takes precedence over `signals`). */
  readonly snapshot?: AttentionSnapshot;
  /** Raw signals reduced internally when `snapshot` is not provided. */
  readonly signals?: AttentionSignals;
  /** Outer icon diameter in pixels (default 40). */
  readonly size?: number;
  /** Active design-token theme mode (default `'dark'`). */
  readonly theme?: AttentionThemeMode;
  /** Explicit reduced-motion override; defaults to `(prefers-reduced-motion: reduce)`. */
  readonly reducedMotion?: boolean;
  /** Whether to display a visible text label beside the icon (default `true`). */
  readonly showLabel?: boolean;
  /** Optional custom inner mark; defaults to the official `hugo-mark` SVG. */
  readonly children?: ReactNode;
  /** Click handler invoked with the snapshot and highest-priority actionable target. */
  readonly onActivate?: (
    snapshot: AttentionSnapshot,
    target?: AttentionTarget,
  ) => void;
  readonly className?: string;
  readonly style?: CSSProperties;
  readonly testId?: string;
}

/**
 * Shared glowing attention rim wrapping the official `hugo-mark` (`CR-009`, `D-052`).
 *
 * - Maps all 5 states strictly to `packages/tokens/tokens.json` colours.
 * - Renders an explicit accessible text label (never colour alone) and numeric badge
 *   capped at `99+` when `badgeCount > 0`.
 * - Collapses all animations cleanly to a high-contrast static ring (double crimson
 *   ring for `urgent`) whenever `prefers-reduced-motion: reduce` is active.
 */
export function HugoAttentionRim({
  snapshot: providedSnapshot,
  signals,
  size = 40,
  theme = 'dark',
  reducedMotion: reducedMotionOverride,
  showLabel = true,
  children,
  onActivate,
  className,
  style,
  testId = 'attention-rim',
}: HugoAttentionRimProps) {
  const snapshot = providedSnapshot ?? computeAttentionState(signals);
  const reducedMotion = usePrefersReducedMotion(reducedMotionOverride);
  const visuals = resolveAttentionVisuals(snapshot.state, theme);
  const badge = snapshot.badgeText ?? formatAttentionBadge(snapshot.badgeCount);
  const animated = !reducedMotion && visuals.animationStyle !== 'none' && visuals.animationStyle !== 'steady';
  const uid = useId().replace(/[^a-zA-Z0-9_-]/g, '');

  const ringStrokeWidth = visuals.doubleStaticRing && reducedMotion ? 22 : 28;
  const clipId = `hugo-attn-clip-${uid}`;
  const rimGradId = `hugo-attn-rim-${uid}`;
  const headGradId = `hugo-attn-head-${uid}`;
  const leftGradId = `hugo-attn-left-${uid}`;
  const rightGradId = `hugo-attn-right-${uid}`;
  const ribbonGradId = `hugo-attn-ribbon-${uid}`;

  const glowShadow = reducedMotion
    ? 'none'
    : snapshot.state === 'urgent'
      ? `0 0 14px ${visuals.rimColor}`
      : snapshot.state === 'attention_needed'
        ? `0 0 12px ${visuals.rimColor}`
        : snapshot.state === 'working'
          ? `0 0 10px ${visuals.secondaryRimColor}`
          : snapshot.state === 'idle'
            ? `0 0 6px ${visuals.rimColor}`
            : 'none';

  const iconContent = (
    <span
      className="relative inline-flex shrink-0 items-center justify-center rounded-full"
      style={{
        width: size,
        height: size,
        boxShadow: glowShadow,
      }}
    >
      <svg
        width={size}
        height={size}
        viewBox="0 0 512 512"
        aria-hidden="true"
        data-testid="attention-rim-svg"
        className="block overflow-visible"
      >
        <defs>
          <clipPath id={clipId}>
            <path d={HUGO_MARK_BODY_PATH} />
          </clipPath>
          <linearGradient id={rimGradId} x1="24" y1="24" x2="488" y2="488" gradientUnits="userSpaceOnUse">
            <stop offset="0%" stopColor={visuals.rimColor} />
            <stop offset="100%" stopColor={visuals.secondaryRimColor} />
          </linearGradient>
          <linearGradient id={headGradId} x1="205" y1="70" x2="312" y2="188" gradientUnits="userSpaceOnUse">
            <stop offset="0%" stopColor="#00DFC4" />
            <stop offset="48%" stopColor="#09B8C8" />
            <stop offset="100%" stopColor="#2366EE" />
          </linearGradient>
          <linearGradient id={leftGradId} x1="78" y1="185" x2="215" y2="442" gradientUnits="userSpaceOnUse">
            <stop offset="0%" stopColor="#00DFCE" />
            <stop offset="68%" stopColor="#178BC0" />
            <stop offset="100%" stopColor="#245BB6" />
          </linearGradient>
          <linearGradient id={rightGradId} x1="318" y1="278" x2="344" y2="448" gradientUnits="userSpaceOnUse">
            <stop offset="0%" stopColor="#145E9B" />
            <stop offset="100%" stopColor="#2357F6" />
          </linearGradient>
          <linearGradient id={ribbonGradId} x1="448" y1="190" x2="225" y2="335" gradientUnits="userSpaceOnUse">
            <stop offset="0%" stopColor="#00C85E" />
            <stop offset="72%" stopColor="#0A9A9C" />
            <stop offset="100%" stopColor="#166DA3" />
          </linearGradient>
        </defs>

        <circle
          cx="256"
          cy="256"
          r="236"
          fill="none"
          stroke={`url(#${rimGradId})`}
          strokeWidth={ringStrokeWidth}
          data-testid="attention-rim-ring"
        >
          {animated && visuals.animationStyle === 'pulse-fast' && (
            <animate
              attributeName="stroke-opacity"
              values="1;0.4;1"
              dur="0.9s"
              repeatCount="indefinite"
            />
          )}
          {animated && visuals.animationStyle === 'breathe' && (
            <animate
              attributeName="stroke-opacity"
              values="1;0.55;1"
              dur="2s"
              repeatCount="indefinite"
            />
          )}
        </circle>

        {visuals.doubleStaticRing && reducedMotion && (
          <circle
            cx="256"
            cy="256"
            r="202"
            fill="none"
            stroke={visuals.rimColor}
            strokeWidth={14}
            data-testid="attention-rim-static-inner-ring"
          />
        )}

        {animated && visuals.animationStyle === 'sweep' && (
          <circle
            cx="256"
            cy="256"
            r="236"
            fill="none"
            stroke={visuals.secondaryRimColor}
            strokeWidth={28}
            strokeLinecap="round"
            strokeDasharray="360 1120"
            data-testid="attention-rim-sweep"
          >
            <animateTransform
              attributeName="transform"
              type="rotate"
              from="0 256 256"
              to="360 256 256"
              dur="1.4s"
              repeatCount="indefinite"
            />
          </circle>
        )}

        {!children && (
          <g
            transform="translate(82 82) scale(0.68)"
            opacity={visuals.desaturateMark ? 0.55 : 1}
            data-testid="attention-hugo-mark"
          >
            <circle
              cx="256"
              cy="128.1"
              r="66.4"
              fill={visuals.desaturateMark ? visuals.rimColor : `url(#${headGradId})`}
            />
            <g clipPath={`url(#${clipId})`}>
              <path
                d={HUGO_MARK_BODY_PATH}
                fill={visuals.desaturateMark ? visuals.rimColor : `url(#${leftGradId})`}
              />
              <path
                d={HUGO_MARK_RIGHT_LEG_PATH}
                fill={visuals.desaturateMark ? visuals.rimColor : `url(#${rightGradId})`}
              />
              <path
                d={HUGO_MARK_RIBBON_PATH}
                fill={visuals.desaturateMark ? visuals.rimColor : `url(#${ribbonGradId})`}
              />
            </g>
          </g>
        )}
      </svg>

      {children && (
        <span
          className="pointer-events-none absolute inset-1.5 flex items-center justify-center overflow-hidden rounded-full"
          style={{
            filter: visuals.desaturateMark ? 'grayscale(100%)' : undefined,
            opacity: visuals.desaturateMark ? 0.7 : 1,
          }}
        >
          {children}
        </span>
      )}

      {badge !== null && (
        <span
          data-testid="attention-badge"
          aria-hidden="true"
          className="absolute -right-1 -top-1 inline-flex min-w-5 items-center justify-center rounded-full px-1.5 py-0.5 text-[11px] font-bold leading-none"
          style={{
            backgroundColor: visuals.rimColor,
            color: visuals.badgeForegroundColor,
          }}
        >
          {badge}
        </span>
      )}
    </span>
  );

  const labelContent = (
    <span
      data-testid="attention-label"
      className={showLabel ? 'text-xs font-medium' : 'sr-only'}
      style={showLabel ? { color: visuals.rimColor } : undefined}
    >
      {snapshot.accessibleLabel}
    </span>
  );

  const sharedDataAttrs = {
    'data-testid': testId,
    'data-attention-state': snapshot.state,
    'data-rim-color': visuals.rimColor,
    'data-rim-secondary-color': visuals.secondaryRimColor,
    'data-reduced-motion': reducedMotion ? 'true' : 'false',
    'data-animated': animated ? 'true' : 'false',
    'aria-label': snapshot.accessibleLabel,
  } as const;

  const containerStyle: CSSProperties = {
    borderColor: visuals.rimColor,
    ...style,
  };

  if (onActivate) {
    return (
      <button
        type="button"
        {...sharedDataAttrs}
        onClick={() => onActivate(snapshot, snapshot.primaryTarget)}
        className={
          className ??
          'hugo-focus-ring inline-flex cursor-pointer items-center gap-2 border-0 bg-transparent p-0 text-left'
        }
        style={containerStyle}
      >
        {iconContent}
        {labelContent}
      </button>
    );
  }

  return (
    <span
      role="status"
      aria-live={snapshot.state === 'urgent' ? 'assertive' : 'polite'}
      {...sharedDataAttrs}
      className={className ?? 'inline-flex items-center gap-2'}
      style={containerStyle}
    >
      {iconContent}
      {labelContent}
    </span>
  );
}

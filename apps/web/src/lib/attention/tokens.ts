import tokensJson from '@hugo/tokens/tokens.json';
import type { AttentionState } from './state';

export type AttentionThemeMode = 'dark' | 'light' | 'high-contrast';

export type AttentionAnimationStyle =
  | 'pulse-fast'
  | 'breathe'
  | 'sweep'
  | 'steady'
  | 'none';

export interface AttentionVisualSpec {
  readonly state: AttentionState;
  readonly theme: AttentionThemeMode;
  /** Primary rim color resolved from packages/tokens/tokens.json. */
  readonly rimColor: string;
  /** Secondary gradient / sweep accent resolved from packages/tokens/tokens.json. */
  readonly secondaryRimColor: string;
  /** Surface fill paired with the attention state. */
  readonly surfaceColor: string;
  /** Ink foreground on solid badge pill. */
  readonly badgeForegroundColor: string;
  /** CSS custom property reference for primary rim color. */
  readonly rimCssVar: string;
  /** CSS custom property reference for secondary rim color. */
  readonly secondaryRimCssVar: string;
  /** CSS custom property reference for surface tint. */
  readonly surfaceCssVar: string;
  /** Normal-motion animation style (collapses to static under prefers-reduced-motion). */
  readonly animationStyle: AttentionAnimationStyle;
  /** Whether the static reduced-motion ring renders a high-contrast double ring. */
  readonly doubleStaticRing: boolean;
  /** Whether the mark should render desaturated (offline). */
  readonly desaturateMark: boolean;
}

type TokenKey = keyof typeof tokensJson.tokens;

function readColorToken(key: TokenKey, theme: AttentionThemeMode): string {
  const entry = tokensJson.tokens[key];
  return String(entry.values[theme]);
}

/**
 * Resolves the canonical token-mapped visual specification for an `AttentionState`
 * from `packages/tokens/tokens.json` (`D-052`).
 */
export function resolveAttentionVisuals(
  state: AttentionState,
  theme: AttentionThemeMode = 'dark',
): AttentionVisualSpec {
  const inverseInk = readColorToken('ink.inverse', theme);

  switch (state) {
    case 'urgent': {
      const errorColor = readColorToken('status.error', theme);
      return {
        state,
        theme,
        rimColor: errorColor,
        secondaryRimColor: errorColor,
        surfaceColor: readColorToken('status.errorSurface', theme),
        badgeForegroundColor: inverseInk,
        rimCssVar: 'var(--hugo-status-error)',
        secondaryRimCssVar: 'var(--hugo-status-error)',
        surfaceCssVar: 'var(--hugo-status-error-surface)',
        animationStyle: 'pulse-fast',
        doubleStaticRing: true,
        desaturateMark: false,
      };
    }
    case 'attention_needed': {
      const warnColor = readColorToken('status.warn', theme);
      return {
        state,
        theme,
        rimColor: warnColor,
        secondaryRimColor: warnColor,
        surfaceColor: readColorToken('status.warnSurface', theme),
        badgeForegroundColor: inverseInk,
        rimCssVar: 'var(--hugo-status-warn)',
        secondaryRimCssVar: 'var(--hugo-status-warn)',
        surfaceCssVar: 'var(--hugo-status-warn-surface)',
        animationStyle: 'breathe',
        doubleStaticRing: false,
        desaturateMark: false,
      };
    }
    case 'working':
      return {
        state,
        theme,
        rimColor: readColorToken('status.info', theme),
        secondaryRimColor: readColorToken('identity.sky', theme),
        surfaceColor: readColorToken('status.infoSurface', theme),
        badgeForegroundColor: inverseInk,
        rimCssVar: 'var(--hugo-status-info)',
        secondaryRimCssVar: 'var(--hugo-identity-sky)',
        surfaceCssVar: 'var(--hugo-status-info-surface)',
        animationStyle: 'sweep',
        doubleStaticRing: false,
        desaturateMark: false,
      };
    case 'idle':
      return {
        state,
        theme,
        rimColor: readColorToken('identity.teal', theme),
        secondaryRimColor: readColorToken('identity.emerald', theme),
        surfaceColor: readColorToken('status.okSurface', theme),
        badgeForegroundColor: inverseInk,
        rimCssVar: 'var(--hugo-identity-teal)',
        secondaryRimCssVar: 'var(--hugo-identity-emerald)',
        surfaceCssVar: 'var(--hugo-status-ok-surface)',
        animationStyle: 'steady',
        doubleStaticRing: false,
        desaturateMark: false,
      };
    case 'offline': {
      const idleColor = readColorToken('status.idle', theme);
      return {
        state,
        theme,
        rimColor: idleColor,
        secondaryRimColor: idleColor,
        surfaceColor: readColorToken('status.idleSurface', theme),
        badgeForegroundColor: inverseInk,
        rimCssVar: 'var(--hugo-status-idle)',
        secondaryRimCssVar: 'var(--hugo-status-idle)',
        surfaceCssVar: 'var(--hugo-status-idle-surface)',
        animationStyle: 'none',
        doubleStaticRing: false,
        desaturateMark: true,
      };
    }
    default: {
      const _exhaustive: never = state;
      return _exhaustive;
    }
  }
}

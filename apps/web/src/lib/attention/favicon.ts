import { useEffect, useRef, useState } from 'react';
import {
  formatAttentionBadge,
  formatAttentionTabTitle,
  type AttentionSnapshot,
} from './state';
import {
  resolveAttentionVisuals,
  type AttentionThemeMode,
} from './tokens';

/**
 * Canonical geometry from `assets/brand/hugo-mark.svg` (`CR-006`).
 */
export const HUGO_MARK_BODY_PATH =
  'M88.8,160.0C103.6,160.0 113.0,170.5 123.9,179.0C130.4,184.1 137.2,188.8 144.1,193.3C184.8,219.9 237.1,233.2 285.5,225.6C318.1,220.5 345.6,209.6 372.8,191.0L391.0,177.3C399.2,170.8 405.5,163.5 416.2,161.1C436.6,156.5 456.1,173.2 456.1,193.7C456.1,208.7 448.0,216.6 437.4,225.8L414.5,245.0C400.4,257.9 389.0,271.7 381.7,289.5C375.4,305.0 373.0,321.1 372.4,337.8C371.8,356.1 372.8,374.7 373.0,393.0C373.2,401.9 374.2,412.3 372.1,420.8C370.4,427.6 366.5,434.5 361.4,439.3C351.6,448.5 339.6,451.9 326.4,449.3C312.2,446.5 300.8,435.3 297.1,421.4C295.1,413.7 295.7,405.4 295.7,397.6C295.6,374.6 298.1,344.8 286.5,324.2C282.6,317.2 277.4,311.5 270.0,308.3C260.6,304.2 249.4,304.6 240.3,309.1C232.8,312.7 227.5,319.2 223.9,326.5C213.4,347.2 215.9,374.2 215.9,396.9C215.9,405.3 216.6,413.9 214.2,422.1C211.9,430.4 206.8,437.6 199.9,442.7C193.3,447.7 184.7,450.3 176.5,450.2C158.8,450.0 142.5,437.1 139.2,419.6C138.0,413.0 138.3,405.6 138.5,398.9L139.0,367.7C139.2,347.0 139.9,326.4 135.1,306.1C130.7,288.1 122.2,271.8 109.8,258.1C100.8,248.0 89.9,239.1 79.6,230.4C73.6,225.3 66.1,219.8 61.6,213.4C57.7,207.8 55.4,201.1 55.3,194.3C55.1,175.4 69.7,160.0 88.8,160.0Z';

export const HUGO_MARK_RIGHT_LEG_PATH =
  'M245.0,300.0 C290.0,295.0 370.0,275.0 440.0,218.0 L440.0,460.0 L245.0,460.0 Z';

export const HUGO_MARK_RIBBON_PATH =
  'M214.8,344.3 C220.3,323.6 224.8,306.8 237.5,289.1 C257.5,261.1 286.3,248.8 315.4,233.3 L354.4,209.9 L470.0,150.0 L476.0,224.0 L416.1,242.4 C396.2,256.9 377.4,270.8 354.4,280.0 C322.0,293.0 288.4,294.9 255.7,305.4 C236.0,308.0 222.0,325.0 214.8,344.3 Z';

function escapeXml(raw: string): string {
  return raw
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;')
    .replaceAll("'", '&apos;');
}

export interface BuildAttentionIconSvgOptions {
  readonly theme?: AttentionThemeMode;
  readonly reducedMotion?: boolean;
  readonly size?: number;
}

/**
 * Generates a self-contained dynamic SVG favicon/icon wrapping the official
 * `hugo-mark` in the state's token-mapped glowing (or static reduced-motion) rim
 * and optional numeric/offline badge (`D-052`).
 */
export function buildAttentionIconSvg(
  snapshot: Pick<AttentionSnapshot, 'state' | 'badgeCount' | 'badgeText' | 'accessibleLabel'>,
  options: BuildAttentionIconSvgOptions = {},
): string {
  const theme = options.theme ?? 'dark';
  const reducedMotion = options.reducedMotion ?? false;
  const rawSize = options.size ?? 64;
  const size = Number.isFinite(rawSize) ? Math.max(16, Math.min(512, Math.floor(rawSize))) : 64;
  const visuals = resolveAttentionVisuals(snapshot.state, theme);
  const badge = snapshot.badgeText ?? formatAttentionBadge(snapshot.badgeCount);
  const bgFill = theme === 'light' ? '#F8F9FB' : '#0A1628';

  const ringStrokeWidth = visuals.doubleStaticRing && reducedMotion ? 22 : 28;
  const innerRing =
    visuals.doubleStaticRing && reducedMotion
      ? `<circle cx="256" cy="256" r="204" fill="none" stroke="${visuals.rimColor}" stroke-width="14"/>`
      : '';

  const ringAnimation =
    !reducedMotion && visuals.animationStyle === 'pulse-fast'
      ? '<animate attributeName="stroke-opacity" values="1;0.45;1" dur="0.9s" repeatCount="indefinite"/>'
      : !reducedMotion && visuals.animationStyle === 'breathe'
        ? '<animate attributeName="stroke-opacity" values="1;0.55;1" dur="2s" repeatCount="indefinite"/>'
        : '';

  const sweepArc =
    snapshot.state === 'working' && !reducedMotion
      ? `<circle cx="256" cy="256" r="232" fill="none" stroke="${visuals.secondaryRimColor}" stroke-width="28" stroke-linecap="round" stroke-dasharray="360 1100"><animateTransform attributeName="transform" type="rotate" from="0 256 256" to="360 256 256" dur="1.4s" repeatCount="indefinite"/></circle>`
      : '';

  const markOpacity = visuals.desaturateMark ? '0.55' : '1';
  const headFill = visuals.desaturateMark ? visuals.rimColor : 'url(#ha-head)';
  const leftFill = visuals.desaturateMark ? visuals.rimColor : 'url(#ha-left)';
  const rightFill = visuals.desaturateMark ? visuals.rimColor : 'url(#ha-right)';
  const ribbonFill = visuals.desaturateMark ? visuals.rimColor : 'url(#ha-ribbon)';

  let badgeMarkup = '';
  if (badge !== null) {
    const pillWidth = badge.length >= 3 ? 196 : badge.length === 2 ? 160 : 128;
    const pillX = 500 - pillWidth;
    const textX = pillX + pillWidth / 2;
    badgeMarkup = [
      `<rect x="${pillX}" y="12" width="${pillWidth}" height="128" rx="64" fill="${visuals.rimColor}" stroke="${bgFill}" stroke-width="14"/>`,
      `<text x="${textX}" y="98" text-anchor="middle" font-family="Inter,system-ui,sans-serif" font-size="78" font-weight="700" fill="${visuals.badgeForegroundColor}">${escapeXml(badge)}</text>`,
    ].join('');
  } else if (snapshot.state === 'urgent') {
    badgeMarkup = `<circle cx="430" cy="82" r="54" fill="${visuals.rimColor}" stroke="${bgFill}" stroke-width="14"/><text x="430" y="106" text-anchor="middle" font-family="Inter,system-ui,sans-serif" font-size="76" font-weight="700" fill="${visuals.badgeForegroundColor}">!</text>`;
  } else if (snapshot.state === 'offline') {
    badgeMarkup = `<circle cx="430" cy="82" r="50" fill="${visuals.rimColor}" stroke="${bgFill}" stroke-width="14"/><line x1="406" y1="58" x2="454" y2="106" stroke="${visuals.badgeForegroundColor}" stroke-width="14" stroke-linecap="round"/>`;
  }

  return [
    `<svg xmlns="http://www.w3.org/2000/svg" width="${size}" height="${size}" viewBox="0 0 512 512" role="img" aria-label="${escapeXml(snapshot.accessibleLabel)}">`,
    '<defs>',
    '<clipPath id="ha-body-clip">',
    `<path d="${HUGO_MARK_BODY_PATH}"/>`,
    '</clipPath>',
    `<linearGradient id="ha-rim" x1="24" y1="24" x2="488" y2="488" gradientUnits="userSpaceOnUse"><stop offset="0%" stop-color="${visuals.rimColor}"/><stop offset="100%" stop-color="${visuals.secondaryRimColor}"/></linearGradient>`,
    '<linearGradient id="ha-head" x1="205" y1="70" x2="312" y2="188" gradientUnits="userSpaceOnUse"><stop offset="0%" stop-color="#00DFC4"/><stop offset="48%" stop-color="#09B8C8"/><stop offset="100%" stop-color="#2366EE"/></linearGradient>',
    '<linearGradient id="ha-left" x1="78" y1="185" x2="215" y2="442" gradientUnits="userSpaceOnUse"><stop offset="0%" stop-color="#00DFCE"/><stop offset="68%" stop-color="#178BC0"/><stop offset="100%" stop-color="#245BB6"/></linearGradient>',
    '<linearGradient id="ha-right" x1="318" y1="278" x2="344" y2="448" gradientUnits="userSpaceOnUse"><stop offset="0%" stop-color="#145E9B"/><stop offset="100%" stop-color="#2357F6"/></linearGradient>',
    '<linearGradient id="ha-ribbon" x1="448" y1="190" x2="225" y2="335" gradientUnits="userSpaceOnUse"><stop offset="0%" stop-color="#00C85E"/><stop offset="72%" stop-color="#0A9A9C"/><stop offset="100%" stop-color="#166DA3"/></linearGradient>',
    '</defs>',
    `<circle cx="256" cy="256" r="244" fill="${bgFill}"/>`,
    `<circle cx="256" cy="256" r="232" fill="none" stroke="url(#ha-rim)" stroke-width="${ringStrokeWidth}">${ringAnimation}</circle>`,
    innerRing,
    sweepArc,
    `<g transform="translate(82 82) scale(0.68)" opacity="${markOpacity}">`,
    `<circle cx="256.0" cy="128.1" r="66.4" fill="${headFill}"/>`,
    '<g clip-path="url(#ha-body-clip)">',
    `<path d="${HUGO_MARK_BODY_PATH}" fill="${leftFill}"/>`,
    `<path d="${HUGO_MARK_RIGHT_LEG_PATH}" fill="${rightFill}"/>`,
    `<path d="${HUGO_MARK_RIBBON_PATH}" fill="${ribbonFill}"/>`,
    '</g>',
    '</g>',
    badgeMarkup,
    '</svg>',
  ].join('');
}

export function svgToDataUrl(svg: string): string {
  return `data:image/svg+xml;charset=utf-8,${encodeURIComponent(svg)}`;
}

export interface AttentionFaviconSyncOptions {
  readonly doc?: Document;
  readonly theme?: AttentionThemeMode;
  readonly reducedMotion?: boolean;
  /**
   * When true, uses `URL.createObjectURL` and immediately revokes the prior
   * Blob URL on every update and on `dispose()`. Defaults to `false` (data URI,
   * zero object-URL allocations).
   */
  readonly useBlobUrl?: boolean;
}

export interface AttentionFaviconController {
  update(
    snapshot: Pick<AttentionSnapshot, 'state' | 'badgeCount' | 'badgeText' | 'accessibleLabel'>,
    override?: { theme?: AttentionThemeMode; reducedMotion?: boolean },
  ): string | null;
  dispose(): void;
}

const FAVICON_MARKER_ATTR = 'data-hugo-attention-favicon';

/**
 * Creates a leak-free controller that reuses a single `<link rel="icon">` node,
 * deduplicates identical updates, revokes any previous Blob URLs, and restores
 * the original favicon on `dispose()`.
 */
export function createAttentionFaviconSync(
  options: AttentionFaviconSyncOptions = {},
): AttentionFaviconController {
  const doc = options.doc ?? (typeof document !== 'undefined' ? document : undefined);
  const useBlobUrl = options.useBlobUrl ?? false;
  let linkEl: HTMLLinkElement | null = null;
  let createdByUs = false;
  let originalHref: string | null = null;
  let originalType: string | null = null;
  let activeBlobUrl: string | null = null;
  let lastRenderKey: string | null = null;
  let lastHref: string | null = null;
  let disposed = false;

  const revokeActiveBlob = () => {
    if (
      activeBlobUrl !== null &&
      typeof URL !== 'undefined' &&
      typeof URL.revokeObjectURL === 'function'
    ) {
      URL.revokeObjectURL(activeBlobUrl);
    }
    activeBlobUrl = null;
  };

  const ensureLink = (): HTMLLinkElement | null => {
    if (!doc || !doc.head) {
      return null;
    }
    if (linkEl && linkEl.isConnected) {
      return linkEl;
    }
    const existing = doc.head.querySelector<HTMLLinkElement>(
      `link[${FAVICON_MARKER_ATTR}="true"], link[rel="icon"]`,
    );
    if (existing) {
      linkEl = existing;
      createdByUs = false;
      originalHref = existing.getAttribute('href');
      originalType = existing.getAttribute('type');
      existing.setAttribute(FAVICON_MARKER_ATTR, 'true');
      return existing;
    }
    const created = doc.createElement('link');
    created.rel = 'icon';
    created.type = 'image/svg+xml';
    created.setAttribute(FAVICON_MARKER_ATTR, 'true');
    doc.head.appendChild(created);
    linkEl = created;
    createdByUs = true;
    return created;
  };

  return {
    update(snapshot, override) {
      if (disposed) {
        return null;
      }
      const target = ensureLink();
      if (!target) {
        return null;
      }
      const theme = override?.theme ?? options.theme ?? 'dark';
      const reducedMotion = override?.reducedMotion ?? options.reducedMotion ?? false;
      const badgeKey = snapshot.badgeText ?? formatAttentionBadge(snapshot.badgeCount) ?? '';
      const renderKey = `${snapshot.state}|${badgeKey}|${theme}|${reducedMotion ? '1' : '0'}`;
      if (renderKey === lastRenderKey && lastHref !== null) {
        return lastHref;
      }

      const svg = buildAttentionIconSvg(snapshot, { theme, reducedMotion });
      let nextHref: string;
      let nextBlobUrl: string | null = null;

      if (
        useBlobUrl &&
        typeof Blob !== 'undefined' &&
        typeof URL !== 'undefined' &&
        typeof URL.createObjectURL === 'function'
      ) {
        nextBlobUrl = URL.createObjectURL(new Blob([svg], { type: 'image/svg+xml' }));
        nextHref = nextBlobUrl;
      } else {
        nextHref = svgToDataUrl(svg);
      }

      target.type = 'image/svg+xml';
      target.setAttribute('href', nextHref);
      target.setAttribute('data-attention-state', snapshot.state);

      revokeActiveBlob();
      activeBlobUrl = nextBlobUrl;
      lastRenderKey = renderKey;
      lastHref = nextHref;
      return nextHref;
    },

    dispose() {
      if (disposed) {
        return;
      }
      disposed = true;
      revokeActiveBlob();
      if (linkEl) {
        if (createdByUs) {
          linkEl.remove();
        } else {
          linkEl.removeAttribute(FAVICON_MARKER_ATTR);
          linkEl.removeAttribute('data-attention-state');
          if (originalHref !== null) {
            linkEl.setAttribute('href', originalHref);
          } else {
            linkEl.removeAttribute('href');
          }
          if (originalType !== null) {
            linkEl.setAttribute('type', originalType);
          } else {
            linkEl.removeAttribute('type');
          }
        }
      }
      linkEl = null;
      lastRenderKey = null;
      lastHref = null;
    },
  };
}

/**
 * Convenience helper to apply a one-shot favicon update on `document.head`
 * without creating duplicate `<link rel="icon">` elements.
 */
export function updateAttentionFavicon(
  snapshot: Pick<AttentionSnapshot, 'state' | 'badgeCount' | 'badgeText' | 'accessibleLabel'>,
  options: Omit<AttentionFaviconSyncOptions, 'useBlobUrl'> = {},
): string | null {
  const doc = options.doc ?? (typeof document !== 'undefined' ? document : undefined);
  if (!doc || !doc.head) {
    return null;
  }
  const svg = buildAttentionIconSvg(snapshot, {
    theme: options.theme,
    reducedMotion: options.reducedMotion,
  });
  const href = svgToDataUrl(svg);
  let link = doc.head.querySelector<HTMLLinkElement>(
    `link[${FAVICON_MARKER_ATTR}="true"], link[rel="icon"]`,
  );
  if (!link) {
    link = doc.createElement('link');
    link.rel = 'icon';
    doc.head.appendChild(link);
  }
  link.type = 'image/svg+xml';
  link.setAttribute(FAVICON_MARKER_ATTR, 'true');
  link.setAttribute('data-attention-state', snapshot.state);
  link.setAttribute('href', href);
  return href;
}

export interface AttentionTitleController {
  update(snapshot: Pick<AttentionSnapshot, 'state' | 'badgeCount' | 'badgeText'>): string;
  dispose(): void;
}

export function createAttentionTitleSync(options?: {
  doc?: Document;
  baseTitle?: string;
}): AttentionTitleController {
  const doc = options?.doc ?? (typeof document !== 'undefined' ? document : undefined);
  const originalTitle = doc?.title ?? '';
  const baseTitle = options?.baseTitle ?? (originalTitle || 'HuGo');

  return {
    update(snapshot) {
      const next = formatAttentionTabTitle(snapshot, baseTitle);
      if (doc) {
        doc.title = next;
      }
      return next;
    },
    dispose() {
      if (doc) {
        doc.title = originalTitle;
      }
    },
  };
}

function readReducedMotionMedia(): boolean {
  if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') {
    return false;
  }
  return window.matchMedia('(prefers-reduced-motion: reduce)').matches;
}

/**
 * React hook subscribing to OS/browser `(prefers-reduced-motion: reduce)` changes.
 */
export function usePrefersReducedMotion(override?: boolean): boolean {
  const [prefersReduced, setPrefersReduced] = useState<boolean>(() =>
    override !== undefined ? override : readReducedMotionMedia(),
  );

  useEffect(() => {
    if (override !== undefined) {
      setPrefersReduced(override);
      return;
    }
    if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') {
      return;
    }
    const mql = window.matchMedia('(prefers-reduced-motion: reduce)');
    setPrefersReduced(mql.matches);
    const onChange = (event: MediaQueryListEvent) => {
      setPrefersReduced(event.matches);
    };
    if (typeof mql.addEventListener === 'function') {
      mql.addEventListener('change', onChange);
      return () => mql.removeEventListener('change', onChange);
    }
    mql.addListener(onChange);
    return () => mql.removeListener(onChange);
  }, [override]);

  return override !== undefined ? override : prefersReduced;
}

/**
 * React hook keeping the document's SVG `<link rel="icon">` and tab title
 * (`(<n>) HuGo`) synced to the live `AttentionSnapshot` with leak-free cleanup.
 */
export function useAttentionDocumentSync(
  snapshot: Pick<AttentionSnapshot, 'state' | 'badgeCount' | 'badgeText' | 'accessibleLabel'>,
  options: {
    theme?: AttentionThemeMode;
    reducedMotion?: boolean;
    baseTitle?: string;
    syncTitle?: boolean;
    useBlobUrl?: boolean;
    doc?: Document;
  } = {},
): void {
  const effectiveReducedMotion = usePrefersReducedMotion(options.reducedMotion);
  const theme = options.theme ?? 'dark';
  const baseTitle = options.baseTitle ?? 'HuGo';
  const syncTitle = options.syncTitle ?? true;
  const useBlobUrl = options.useBlobUrl ?? false;
  const doc = options.doc;

  const controllersRef = useRef<{
    favicon: AttentionFaviconController | null;
    title: AttentionTitleController | null;
  }>({ favicon: null, title: null });

  useEffect(() => {
    const faviconCtrl = createAttentionFaviconSync({ doc, useBlobUrl });
    const titleCtrl = syncTitle ? createAttentionTitleSync({ doc, baseTitle }) : null;
    controllersRef.current = { favicon: faviconCtrl, title: titleCtrl };
    return () => {
      faviconCtrl.dispose();
      titleCtrl?.dispose();
      controllersRef.current = { favicon: null, title: null };
    };
  }, [doc, baseTitle, syncTitle, useBlobUrl]);

  useEffect(() => {
    controllersRef.current.favicon?.update(
      {
        state: snapshot.state,
        badgeCount: snapshot.badgeCount,
        badgeText: snapshot.badgeText,
        accessibleLabel: snapshot.accessibleLabel,
      },
      { theme, reducedMotion: effectiveReducedMotion },
    );
    controllersRef.current.title?.update({
      state: snapshot.state,
      badgeCount: snapshot.badgeCount,
      badgeText: snapshot.badgeText,
    });
  }, [
    doc,
    baseTitle,
    syncTitle,
    useBlobUrl,
    snapshot.state,
    snapshot.badgeCount,
    snapshot.badgeText,
    snapshot.accessibleLabel,
    theme,
    effectiveReducedMotion,
  ]);
}

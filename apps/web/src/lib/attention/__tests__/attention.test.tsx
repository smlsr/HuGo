import { readdirSync, readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { act, render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  ATTENTION_PRIORITY,
  ATTENTION_STATES,
  AttentionEventTracker,
  HugoAttentionRim,
  buildAttentionIconSvg,
  compareAttentionPriority,
  computeAttentionState,
  createAttentionFaviconSync,
  createAttentionTitleSync,
  formatAttentionBadge,
  formatAttentionTabTitle,
  mergeAttentionSnapshots,
  pickHighestPriorityState,
  resolveAttentionVisuals,
  updateAttentionFavicon,
  useAttentionDocumentSync,
  type AttentionSnapshot,
  type AttentionState,
} from '../index';

const HERE = dirname(fileURLToPath(import.meta.url));
const ATTENTION_DIR = join(HERE, '..');

function mockMatchMedia(initialMatches: boolean) {
  let matches = initialMatches;
  const listeners = new Set<(event: MediaQueryListEvent) => void>();

  const mql = {
    get matches() {
      return matches;
    },
    media: '(prefers-reduced-motion: reduce)',
    onchange: null,
    addEventListener: (_type: string, cb: (event: MediaQueryListEvent) => void) => {
      listeners.add(cb);
    },
    removeEventListener: (_type: string, cb: (event: MediaQueryListEvent) => void) => {
      listeners.delete(cb);
    },
    addListener: (cb: (event: MediaQueryListEvent) => void) => {
      listeners.add(cb);
    },
    removeListener: (cb: (event: MediaQueryListEvent) => void) => {
      listeners.delete(cb);
    },
    dispatchEvent: () => true,
  } as unknown as MediaQueryList;

  vi.stubGlobal('matchMedia', vi.fn(() => mql));

  return {
    setMatches(next: boolean) {
      matches = next;
      const evt = { matches: next, media: mql.media } as MediaQueryListEvent;
      for (const listener of listeners) {
        listener(evt);
      }
    },
  };
}

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  document.head.querySelectorAll('link[rel="icon"]').forEach((el) => el.remove());
  document.title = '';
});

describe('CAP-ATTENTION-VISUAL TypeScript attention state & visual rim', () => {
  it('AC1: Given concurrent active run + pending MFA prompt + failed run, priority resolution picks urgent > attention_needed > working > idle > offline identically', () => {
    expect(ATTENTION_PRIORITY).toEqual({
      urgent: 1,
      attention_needed: 2,
      working: 3,
      idle: 4,
      offline: 5,
    });

    // Concurrent active run + pending MFA prompt + failed run -> urgent wins.
    const urgentSnap = computeAttentionState({
      activeRuns: 2,
      pendingMfaPrompts: 1,
      pendingApprovals: 3,
      failedRuns: 1,
      online: true,
    });
    expect(urgentSnap.state).toBe('urgent');
    expect(urgentSnap.priority).toBe(1);
    expect(urgentSnap.badgeCount).toBe(1);
    expect(urgentSnap.badgeText).toBe('1');
    expect(urgentSnap.accessibleLabel).toBe('Urgent attention required (1)');

    // Clear failed run -> attention_needed wins over working.
    const attnSnap = computeAttentionState({
      activeRuns: 2,
      pendingMfaPrompts: 1,
      pendingApprovals: 2,
      pendingDiscoveryConsents: 1,
      failedRuns: 0,
      online: true,
    });
    expect(attnSnap.state).toBe('attention_needed');
    expect(attnSnap.priority).toBe(2);
    expect(attnSnap.badgeCount).toBe(4);
    expect(attnSnap.badgeText).toBe('4');
    expect(attnSnap.accessibleLabel).toBe('Needs your input (4)');

    // Clear pending inputs -> working wins over idle.
    const workingSnap = computeAttentionState({
      activeRuns: 3,
      online: true,
    });
    expect(workingSnap.state).toBe('working');
    expect(workingSnap.priority).toBe(3);
    expect(workingSnap.badgeCount).toBe(3);
    expect(workingSnap.accessibleLabel).toBe('Working (3 active)');

    // Clear active runs while online -> idle wins over offline.
    const idleSnap = computeAttentionState({ online: true });
    expect(idleSnap.state).toBe('idle');
    expect(idleSnap.priority).toBe(4);
    expect(idleSnap.badgeCount).toBe(0);
    expect(idleSnap.badgeText).toBeNull();
    expect(idleSnap.accessibleLabel).toBe('Ready');

    // Offline with no higher-priority alerts -> offline.
    const offlineSnap = computeAttentionState({ online: false });
    expect(offlineSnap.state).toBe('offline');
    expect(offlineSnap.priority).toBe(5);
    expect(offlineSnap.badgeCount).toBe(0);
    expect(offlineSnap.accessibleLabel).toBe('Offline — reconnecting');
    expect(offlineSnap.isOffline).toBe(true);

    // Offline while a local failed run exists still prioritizes urgent over offline.
    const offlineUrgent = computeAttentionState({ online: false, failedRuns: 2 });
    expect(offlineUrgent.state).toBe('urgent');
    expect(offlineUrgent.isOffline).toBe(true);

    // Tie-breaking & aggregation helpers obey identical order.
    const sorted = [...ATTENTION_STATES].reverse().sort(compareAttentionPriority);
    expect(sorted).toEqual(['urgent', 'attention_needed', 'working', 'idle', 'offline']);
    expect(pickHighestPriorityState(['offline', 'idle'])).toBe('idle');
    expect(pickHighestPriorityState(['offline', 'working', 'attention_needed'])).toBe(
      'attention_needed',
    );
    expect(mergeAttentionSnapshots([offlineSnap, idleSnap]).state).toBe('idle');
    expect(mergeAttentionSnapshots([offlineSnap, workingSnap, attnSnap, urgentSnap]).state).toBe(
      'urgent',
    );

    // Numeric badge caps and defensive clamping.
    expect(formatAttentionBadge(-5)).toBeNull();
    expect(formatAttentionBadge(0)).toBeNull();
    expect(formatAttentionBadge(Number.NaN)).toBeNull();
    expect(formatAttentionBadge(1)).toBe('1');
    expect(formatAttentionBadge(99)).toBe('99');
    expect(formatAttentionBadge(100)).toBe('99+');
    expect(formatAttentionBadge(250, 9)).toBe('9+');

    // Event-stream folding matches identical priority order and primary targets.
    let tracker = new AttentionEventTracker()
      .applyEvent({ type: 'run.started', run_id: 'run_1', bot_id: 'atlas' })
      .applyEvent({
        type: 'signin.requested',
        bot_id: 'atlas',
        conversation_id: 'conv_1',
        data: { request_id: 'mfa_1', kind: 'mfa' },
      })
      .applyEvent({ type: 'run.failed', run_id: 'run_2', bot_id: 'atlas', conversation_id: 'conv_1' });

    expect(tracker.toSnapshot().state).toBe('urgent');
    expect(tracker.toSnapshot().primaryTarget?.kind).toBe('failed_run');

    tracker = tracker.acknowledgeFailedRun('run_2');
    expect(tracker.toSnapshot().state).toBe('attention_needed');
    expect(tracker.toSnapshot().primaryTarget?.kind).toBe('mfa');

    tracker = tracker.applyEvent({ type: 'signin.finished', data: { request_id: 'mfa_1' } });
    expect(tracker.toSnapshot().state).toBe('working');

    tracker = tracker.applyEvent({ type: 'run.finished', run_id: 'run_1' });
    expect(tracker.toSnapshot().state).toBe('idle');

    tracker = tracker.setOnline(false);
    expect(tracker.toSnapshot().state).toBe('offline');
  });

  it('AC2: Given each of the 5 states, HugoAttentionRim renders token-mapped rim colour, capped badge count (when > 0), explicit accessible text label, and click activation', async () => {
    mockMatchMedia(false);
    const user = userEvent.setup();

    const cases: Array<{
      state: AttentionState;
      snapshot: AttentionSnapshot;
      expectedRim: string;
      expectedSecondary: string;
      expectedBadge: string | null;
      expectedLabel: string;
    }> = [
      {
        state: 'urgent',
        snapshot: computeAttentionState({
          failedRuns: 2,
          targets: [{ kind: 'failed_run', id: 'run_9', route: '/bots/atlas/c/conv_1' }],
        }),
        expectedRim: '#F87171',
        expectedSecondary: '#F87171',
        expectedBadge: '2',
        expectedLabel: 'Urgent attention required (2)',
      },
      {
        state: 'attention_needed',
        snapshot: computeAttentionState({
          pendingApprovals: 120,
          targets: [{ kind: 'approval', id: 'apr_1', route: '/approvals' }],
        }),
        expectedRim: '#F5B841',
        expectedSecondary: '#F5B841',
        expectedBadge: '99+',
        expectedLabel: 'Needs your input (99+)',
      },
      {
        state: 'working',
        snapshot: computeAttentionState({ activeRuns: 3 }),
        expectedRim: '#60A5FA',
        expectedSecondary: '#38BDF8',
        expectedBadge: '3',
        expectedLabel: 'Working (3 active)',
      },
      {
        state: 'idle',
        snapshot: computeAttentionState({ online: true }),
        expectedRim: '#18D4C2',
        expectedSecondary: '#1AD674',
        expectedBadge: null,
        expectedLabel: 'Ready',
      },
      {
        state: 'offline',
        snapshot: computeAttentionState({ online: false }),
        expectedRim: '#949DB2',
        expectedSecondary: '#949DB2',
        expectedBadge: null,
        expectedLabel: 'Offline — reconnecting',
      },
    ];

    for (const c of cases) {
      const visuals = resolveAttentionVisuals(c.state, 'dark');
      expect(visuals.rimColor).toBe(c.expectedRim);
      expect(visuals.secondaryRimColor).toBe(c.expectedSecondary);

      const onActivate = vi.fn();
      const { unmount } = render(
        <HugoAttentionRim snapshot={c.snapshot} theme="dark" onActivate={onActivate} />,
      );

      const rim = screen.getByTestId('attention-rim');
      expect(rim).toHaveAttribute('data-attention-state', c.state);
      expect(rim).toHaveAttribute('data-rim-color', c.expectedRim);
      expect(rim).toHaveAttribute('data-rim-secondary-color', c.expectedSecondary);
      expect(rim).toHaveAttribute('aria-label', c.expectedLabel);

      const label = screen.getByTestId('attention-label');
      expect(label).toHaveTextContent(c.expectedLabel);

      if (c.expectedBadge !== null) {
        expect(screen.getByTestId('attention-badge')).toHaveTextContent(c.expectedBadge);
      } else {
        expect(screen.queryByTestId('attention-badge')).not.toBeInTheDocument();
      }

      expect(screen.getByTestId('attention-hugo-mark')).toBeInTheDocument();

      await user.click(rim);
      expect(onActivate).toHaveBeenCalledWith(c.snapshot, c.snapshot.primaryTarget);
      unmount();
    }

    // Also confirm light and high-contrast themes resolve from tokens.json.
    expect(resolveAttentionVisuals('urgent', 'light').rimColor).toBe('#B91C1C');
    expect(resolveAttentionVisuals('attention_needed', 'high-contrast').rimColor).toBe('#FACC15');
  });

  it('AC3: When prefers-reduced-motion is active, animations stop cleanly and render high-contrast static rim; dynamic SVG favicon & tab title update without memory leaks', () => {
    const media = mockMatchMedia(false);

    // 1. Normal motion animates working sweep & urgent pulse; toggling prefers-reduced-motion stops all animation.
    const urgentSnap = computeAttentionState({ failedRuns: 1 });
    const { rerender, unmount } = render(<HugoAttentionRim snapshot={urgentSnap} />);

    expect(screen.getByTestId('attention-rim')).toHaveAttribute('data-reduced-motion', 'false');
    expect(screen.getByTestId('attention-rim')).toHaveAttribute('data-animated', 'true');
    expect(document.querySelector('animate')).toBeInTheDocument();
    expect(screen.queryByTestId('attention-rim-static-inner-ring')).not.toBeInTheDocument();

    act(() => {
      media.setMatches(true);
    });

    expect(screen.getByTestId('attention-rim')).toHaveAttribute('data-reduced-motion', 'true');
    expect(screen.getByTestId('attention-rim')).toHaveAttribute('data-animated', 'false');
    expect(document.querySelector('animate')).not.toBeInTheDocument();
    expect(document.querySelector('animateTransform')).not.toBeInTheDocument();
    // Urgent reduced-motion renders static double crimson ring.
    expect(screen.getByTestId('attention-rim-static-inner-ring')).toBeInTheDocument();

    // Working under reduced-motion stops rotating sweep too.
    rerender(<HugoAttentionRim snapshot={computeAttentionState({ activeRuns: 2 })} />);
    expect(screen.getByTestId('attention-rim')).toHaveAttribute('data-animated', 'false');
    expect(screen.queryByTestId('attention-rim-sweep')).not.toBeInTheDocument();
    expect(document.querySelector('animateTransform')).not.toBeInTheDocument();
    unmount();

    // 2. Dynamic SVG favicon generation strips animations when reducedMotion is true.
    const animatedSvg = buildAttentionIconSvg(urgentSnap, { reducedMotion: false });
    const staticSvg = buildAttentionIconSvg(urgentSnap, { reducedMotion: true });
    expect(animatedSvg).toContain('<animate ');
    expect(staticSvg).not.toContain('<animate ');
    expect(staticSvg).not.toContain('<animateTransform');
    expect(staticSvg).toContain('#F87171');

    // 3. Leak-free favicon reuse across 50 transitions (single <link>, no duplicate DOM nodes).
    const existingFavicon = document.createElement('link');
    existingFavicon.rel = 'icon';
    existingFavicon.href = '/favicon.ico';
    document.head.appendChild(existingFavicon);

    const faviconSync = createAttentionFaviconSync({ doc: document, theme: 'dark' });
    const sequence = [
      computeAttentionState({ online: true }),
      computeAttentionState({ activeRuns: 1 }),
      computeAttentionState({ pendingApprovals: 3 }),
      computeAttentionState({ failedRuns: 1 }),
      computeAttentionState({ online: false }),
    ];
    for (let i = 0; i < 50; i += 1) {
      faviconSync.update(sequence[i % sequence.length]!, { reducedMotion: i % 2 === 0 });
    }
    expect(document.head.querySelectorAll('link[rel="icon"]').length).toBe(1);
    expect(existingFavicon.getAttribute('href')).toMatch(/^data:image\/svg\+xml;charset=utf-8,/);

    // Dispose cleanly restores original favicon href.
    faviconSync.dispose();
    expect(existingFavicon.getAttribute('href')).toBe('/favicon.ico');

    // 4. Blob URL mode revokes every replaced Blob URL on update and on dispose (zero leaks).
    let blobSeq = 0;
    const createdBlobs: string[] = [];
    const revokedBlobs: string[] = [];
    const createObjUrlSpy = vi
      .spyOn(URL, 'createObjectURL')
      .mockImplementation(() => {
        blobSeq += 1;
        const id = `blob:hugo-attn-${blobSeq}`;
        createdBlobs.push(id);
        return id;
      });
    const revokeObjUrlSpy = vi
      .spyOn(URL, 'revokeObjectURL')
      .mockImplementation((url: string) => {
        revokedBlobs.push(url);
      });

    const blobSync = createAttentionFaviconSync({ doc: document, useBlobUrl: true });
    blobSync.update(computeAttentionState({ online: true }));
    blobSync.update(computeAttentionState({ activeRuns: 2 }));
    blobSync.update(computeAttentionState({ pendingApprovals: 5 }));
    // Identical update is deduplicated (no new blob allocated).
    blobSync.update(computeAttentionState({ pendingApprovals: 5 }));
    expect(createdBlobs).toHaveLength(3);
    expect(revokedBlobs).toEqual(['blob:hugo-attn-1', 'blob:hugo-attn-2']);

    blobSync.dispose();
    expect(revokedBlobs).toEqual(['blob:hugo-attn-1', 'blob:hugo-attn-2', 'blob:hugo-attn-3']);
    expect(createObjUrlSpy).toHaveBeenCalledTimes(3);
    expect(revokeObjUrlSpy).toHaveBeenCalledTimes(3);

    // 5. Tab title prefix helper + React document sync hook with cleanup.
    expect(formatAttentionTabTitle(computeAttentionState({ pendingApprovals: 4 }))).toBe('(4) HuGo');
    expect(formatAttentionTabTitle(computeAttentionState({ failedRuns: 120 }))).toBe('(99+) HuGo');
    expect(formatAttentionTabTitle(computeAttentionState({ activeRuns: 2 }))).toBe('HuGo');
    expect(formatAttentionTabTitle(computeAttentionState({ online: true }))).toBe('HuGo');
    expect(formatAttentionTabTitle(computeAttentionState({ online: false }))).toBe('HuGo');

    document.title = 'HuGo';
    const titleSync = createAttentionTitleSync({ doc: document, baseTitle: 'HuGo' });
    titleSync.update(computeAttentionState({ pendingApprovals: 7 }));
    expect(document.title).toBe('(7) HuGo');
    titleSync.dispose();
    expect(document.title).toBe('HuGo');

    // One-shot helper reuses the single link without leaks.
    updateAttentionFavicon(computeAttentionState({ pendingApprovals: 2 }), { doc: document });
    expect(document.head.querySelectorAll('link[rel="icon"]').length).toBe(1);

    function SyncHarness({ snap }: { snap: AttentionSnapshot }) {
      useAttentionDocumentSync(snap, { doc: document, baseTitle: 'HuGo' });
      return null;
    }

    const hookRender = render(
      <SyncHarness snap={computeAttentionState({ pendingApprovals: 5 })} />,
    );
    expect(document.title).toBe('(5) HuGo');
    expect(document.head.querySelector('link[rel="icon"]')).toHaveAttribute(
      'data-attention-state',
      'attention_needed',
    );
    hookRender.unmount();
    expect(document.title).toBe('HuGo');
  });

  it('AC4: TypeScript attention package obeys NFR hygiene (no vendor telemetry, no role checks, no hard-coded versions)', () => {
    const sourceFiles = readdirSync(ATTENTION_DIR)
      .filter((name) => /\.(?:ts|tsx)$/.test(name))
      .map((name) => ({
        name,
        content: readFileSync(join(ATTENTION_DIR, name), 'utf8'),
      }));

    expect(sourceFiles.length).toBeGreaterThanOrEqual(4);
    for (const file of sourceFiles) {
      expect(file.content).not.toMatch(/dd-trace|datadog|statsd|prom-client|@sentry/i);
      expect(file.content).not.toMatch(/\brole\s*(?:===|!==|==|!=)/);
      expect(file.content).not.toMatch(/\b\d+\.\d+\.\d+\.\d+\.[0-9a-f]{9}\b/);
    }
  });
});

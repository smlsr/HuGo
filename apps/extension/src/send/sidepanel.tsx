import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react';
import type {
  EventMessageBlock,
  ToolFinishedData,
  ToolStartedData,
} from '@hugo/api-client-ts';
import {
  EXTENSION_BUILD_INFO,
  type ExtensionBuildInfo,
} from '../core/buildinfo.ts';
import type { Bot, ConnectionState } from '../core/connection.ts';
import { DEFAULT_CLOUD_BASE_URL } from '../core/storage.ts';
import {
  evaluateSiteBlocklist,
  sanitizeSourceUrl,
  wrapUntrustedContent,
} from './blocklist.ts';
import {
  hasCapability,
  type ExtensionApiClient,
  type MyPermissions,
  type SidePanelMessageRecord,
} from './client.ts';
import {
  ConsoleSendLogger,
  createSendLogEvent,
  type ExtSendLogger,
} from './logging.ts';

export type SidePanelActivityItem =
  | { readonly state: 'running'; readonly data: ToolStartedData }
  | { readonly state: 'finished'; readonly data: ToolFinishedData };

export interface ActivePageSnapshot {
  readonly url: string;
  readonly title?: string;
  readonly text?: string;
  readonly compactTree?: string;
}

export interface AttachedPageContext {
  readonly url: string;
  readonly title: string;
  readonly snapshotText: string;
  readonly tainted: true;
}

export interface SidePanelChatProps {
  readonly api: ExtensionApiClient;
  readonly logger?: ExtSendLogger;
  readonly buildInfo?: ExtensionBuildInfo;
  readonly initialBotId?: string;
  readonly initialActivities?: readonly SidePanelActivityItem[];
  readonly extraBlockedDomains?: readonly string[];
  readonly getActivePage?: () => Promise<ActivePageSnapshot | undefined>;
  readonly onOpenUrl?: (url: string) => void;
}

type SidePanelViewState =
  | { readonly kind: 'loading' }
  | {
      readonly kind: 'ready';
      readonly connection: Extract<ConnectionState, { mode: 'native' | 'cloud' }>;
      readonly bots: readonly Bot[];
    }
  | {
      readonly kind: 'empty';
      readonly connection: Extract<ConnectionState, { mode: 'native' | 'cloud' }>;
    }
  | {
      readonly kind: 'offline';
      readonly connection?: ConnectionState;
      readonly message: string;
    }
  | {
      readonly kind: 'error';
      readonly connection?: ConnectionState;
      readonly message: string;
    };

function defaultOpenUrl(url: string): void {
  if (typeof chrome !== 'undefined' && chrome.tabs?.create) {
    void chrome.tabs.create({ url });
    return;
  }
  if (typeof window !== 'undefined' && typeof window.open === 'function') {
    window.open(url, '_blank', 'noopener,noreferrer');
  }
}

/**
 * Self-contained DOM extractor executed inside the active page via
 * `chrome.scripting.executeScript({ func })` (zero external closure refs).
 * Rejects selections intersecting editable or sensitive controls and strips
 * all form/hidden/sensitive elements before reading fallback page text.
 */
export function extractSafeActivePageText(): string {
  const sensitiveOrEditableSelector =
    'input, textarea, select, [contenteditable], [data-sensitive="true"]';
  const domStripSelector =
    'input, textarea, select, [contenteditable], [hidden], [aria-hidden="true"], script, style, noscript, template, [data-sensitive="true"]';

  const isEditableOrSensitiveNode = (node: Node | null): boolean => {
    if (!node) return false;
    const el =
      node.nodeType === Node.ELEMENT_NODE
        ? (node as Element)
        : node.parentElement;
    if (!el) return false;
    if (el.closest(sensitiveOrEditableSelector)) return true;
    return (el as HTMLElement).isContentEditable === true;
  };

  const sel = window.getSelection?.();
  if (sel && sel.rangeCount > 0 && !sel.isCollapsed) {
    let intersectsSensitive = isEditableOrSensitiveNode(document.activeElement);
    const safeParts: string[] = [];
    for (let i = 0; i < sel.rangeCount && !intersectsSensitive; i += 1) {
      const range = sel.getRangeAt(i);
      if (
        isEditableOrSensitiveNode(range.startContainer) ||
        isEditableOrSensitiveNode(range.endContainer) ||
        isEditableOrSensitiveNode(range.commonAncestorContainer)
      ) {
        intersectsSensitive = true;
        break;
      }
      const ancestorEl =
        range.commonAncestorContainer.nodeType === Node.ELEMENT_NODE
          ? (range.commonAncestorContainer as Element)
          : range.commonAncestorContainer.parentElement;
      if (ancestorEl) {
        const candidates = ancestorEl.querySelectorAll(
          sensitiveOrEditableSelector,
        );
        for (const cand of Array.from(candidates)) {
          try {
            if (
              typeof range.intersectsNode === 'function' &&
              range.intersectsNode(cand)
            ) {
              intersectsSensitive = true;
              break;
            }
          } catch {
            // Ignore range intersection errors on detached nodes.
          }
        }
      }
      if (intersectsSensitive) {
        break;
      }
      const frag = range.cloneContents();
      frag.querySelectorAll(domStripSelector).forEach((n) => n.remove());
      const txt = (frag.textContent ?? '').replace(/\s+/g, ' ').trim();
      if (txt) {
        safeParts.push(txt);
      }
    }
    if (!intersectsSensitive && safeParts.length > 0) {
      return safeParts.join(' ').slice(0, 8000);
    }
    if (intersectsSensitive) {
      return '';
    }
  }

  const body = document.body;
  if (
    !body ||
    body.matches(domStripSelector) ||
    (body as HTMLElement).isContentEditable === true
  ) {
    return '';
  }
  const clone = body.cloneNode(true) as HTMLElement;
  clone.querySelectorAll(domStripSelector).forEach((node) => node.remove());
  return (clone.innerText || clone.textContent || '')
    .replace(/\s+/g, ' ')
    .trim()
    .slice(0, 8000);
}

export async function defaultGetActivePage(
  extraBlockedDomains?: readonly string[],
): Promise<ActivePageSnapshot | undefined> {
  if (typeof chrome === 'undefined' || !chrome.tabs?.query) {
    return undefined;
  }
  const tabs = await chrome.tabs.query({ active: true, currentWindow: true });
  const active = tabs[0];
  if (!active || !active.url) {
    return undefined;
  }
  let text: string | undefined;
  if (
    active.id !== undefined &&
    !evaluateSiteBlocklist(active.url, extraBlockedDomains).blocked &&
    typeof chrome.scripting?.executeScript === 'function'
  ) {
    try {
      const results = await chrome.scripting.executeScript({
        target: { tabId: active.id },
        func: extractSafeActivePageText,
      });
      const first = results?.[0]?.result;
      if (typeof first === 'string' && first.trim() !== '') {
        text = first.trim();
      }
    } catch {
      // Fall back to tab metadata when host scripting permission is unavailable.
    }
  }
  return {
    url: active.url,
    ...(active.title ? { title: active.title } : {}),
    ...(text ? { text } : {}),
  };
}

function statusBadgeMeta(view: SidePanelViewState): {
  readonly label: string;
  readonly tone: 'ok' | 'info' | 'warn' | 'error' | 'idle';
} {
  switch (view.kind) {
    case 'loading':
      return { label: 'Connecting', tone: 'info' };
    case 'ready':
      return { label: view.connection.label, tone: 'ok' };
    case 'empty':
      return { label: `${view.connection.label} — No bots`, tone: 'idle' };
    case 'offline':
      return { label: 'Offline', tone: 'warn' };
    case 'error':
      return { label: 'Connection error', tone: 'error' };
    default: {
      const exhaustive: never = view;
      return exhaustive;
    }
  }
}

function toneColors(tone: 'ok' | 'info' | 'warn' | 'error' | 'idle'): {
  readonly bg: string;
  readonly fg: string;
  readonly border: string;
} {
  switch (tone) {
    case 'ok':
      return {
        bg: 'var(--hugo-status-ok-surface, #0e2e24)',
        fg: 'var(--hugo-status-ok, #34d399)',
        border: 'var(--hugo-status-ok, #34d399)',
      };
    case 'info':
      return {
        bg: 'var(--hugo-status-info-surface, #132544)',
        fg: 'var(--hugo-status-info, #60a5fa)',
        border: 'var(--hugo-status-info, #60a5fa)',
      };
    case 'warn':
      return {
        bg: 'var(--hugo-status-warn-surface, #362912)',
        fg: 'var(--hugo-status-warn, #f5b841)',
        border: 'var(--hugo-status-warn, #f5b841)',
      };
    case 'error':
      return {
        bg: 'var(--hugo-status-error-surface, #3a191c)',
        fg: 'var(--hugo-status-error, #f87171)',
        border: 'var(--hugo-status-error, #f87171)',
      };
    case 'idle':
      return {
        bg: 'var(--hugo-fill-subtle, #161f33)',
        fg: 'var(--hugo-ink-secondary, #b0bacd)',
        border: 'var(--hugo-fill-border, #2a3650)',
      };
    default: {
      const exhaustive: never = tone;
      return exhaustive;
    }
  }
}

function renderMessageBlock(block: EventMessageBlock, index: number): ReactNode {
  switch (block.kind) {
    case 'text':
      return (
        <p key={index} style={{ margin: 0, whiteSpace: 'pre-wrap' }}>
          {block.text ?? ''}
        </p>
      );
    case 'thinking':
      return (
        <p
          key={index}
          style={{
            margin: 0,
            fontStyle: 'italic',
            color: 'var(--hugo-ink-muted, #949db2)',
            fontSize: 'var(--hugo-type-caption-size, 12px)',
          }}
        >
          {block.text ?? 'Thinking…'}
        </p>
      );
    case 'image':
      return (
        <div
          key={index}
          style={{
            border: '1px solid var(--hugo-fill-border, #2a3650)',
            borderRadius: 'var(--hugo-radius-sm, 6px)',
            padding: '4px 8px',
            fontFamily: 'var(--hugo-type-font-mono, monospace)',
            fontSize: 'var(--hugo-type-caption-size, 12px)',
            color: 'var(--hugo-ink-secondary, #b0bacd)',
          }}
        >
          Image attachment: {block.ref ?? block.mime_type ?? 'image'}
        </div>
      );
    case 'tool_call':
    case 'tool_result':
      return (
        <div
          key={index}
          style={{
            fontFamily: 'var(--hugo-type-font-mono, monospace)',
            fontSize: 'var(--hugo-type-caption-size, 12px)',
            color: 'var(--hugo-ink-code, #7dd3fc)',
          }}
        >
          [{block.kind}] {block.ref ?? block.text ?? ''}
        </div>
      );
    default: {
      const exhaustive: never = block.kind;
      return exhaustive;
    }
  }
}

function SidePanelActivityRow({
  activity,
}: {
  readonly activity: SidePanelActivityItem;
}) {
  const [open, setOpen] = useState(false);
  const label =
    activity.state === 'running'
      ? 'Running'
      : activity.data.outcome === 'ok'
        ? 'Done'
        : activity.data.outcome === 'denied'
          ? 'Denied'
          : 'Error';
  const tone: 'info' | 'ok' | 'warn' | 'error' =
    activity.state === 'running'
      ? 'info'
      : activity.data.outcome === 'ok'
        ? 'ok'
        : activity.data.outcome === 'denied'
          ? 'warn'
          : 'error';
  const colors = toneColors(tone);

  return (
    <div
      style={{
        border: '1px solid var(--hugo-fill-border, #2a3650)',
        borderRadius: 'var(--hugo-radius-md, 8px)',
        backgroundColor: 'var(--hugo-fill-subtle, #161f33)',
      }}
    >
      <button
        type="button"
        data-testid="activity-row"
        data-call-id={activity.data.call_id}
        aria-expanded={open}
        onClick={() => setOpen((prev) => !prev)}
        style={{
          width: '100%',
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          gap: '8px',
          padding: '8px 10px',
          background: 'transparent',
          border: 0,
          color: 'var(--hugo-ink-primary, #f1f5f9)',
          cursor: 'pointer',
          textAlign: 'left',
        }}
      >
        <span style={{ display: 'flex', alignItems: 'center', gap: '6px', minWidth: 0 }}>
          <code style={{ color: 'var(--hugo-ink-code, #7dd3fc)', fontSize: '12px' }}>
            {activity.data.tool}
          </code>
          <span style={{ fontSize: '13px' }}>{activity.data.summary}</span>
        </span>
        <span
          style={{
            padding: '2px 6px',
            borderRadius: '999px',
            fontSize: '11px',
            fontWeight: 600,
            backgroundColor: colors.bg,
            color: colors.fg,
            border: `1px solid ${colors.border}`,
          }}
        >
          {label}
        </span>
      </button>
      {open && (
        <div
          data-testid="activity-row-detail"
          style={{
            borderTop: '1px solid var(--hugo-fill-border, #2a3650)',
            padding: '8px 10px',
            fontSize: '12px',
            color: 'var(--hugo-ink-secondary, #b0bacd)',
          }}
        >
          <div>
            Kind: <code>{activity.data.kind}</code> · Decision:{' '}
            <code>{activity.data.decision}</code>
          </div>
          {activity.state === 'finished' && activity.data.error && (
            <div style={{ color: 'var(--hugo-status-error, #f87171)' }}>
              Error: {activity.data.error}
            </div>
          )}
        </div>
      )}
    </div>
  );
}

/**
 * MV3 side panel chat reusing HUGO's web chat message/activity/composer
 * contracts (`@hugo/api-client-ts` `EventMessageBlock`, `data-testid`s, five
 * screen states, Casbin `getMyPermissions` gating, and `ui-version` footer)
 * plus a blocklist-enforced `use this page` attach control.
 */
export function ExtensionSidePanelChat({
  api,
  logger: loggerProp,
  buildInfo = EXTENSION_BUILD_INFO,
  initialBotId,
  initialActivities = [],
  extraBlockedDomains = [],
  getActivePage,
  onOpenUrl = defaultOpenUrl,
}: SidePanelChatProps) {
  const [logger] = useState<ExtSendLogger>(
    () => loggerProp ?? new ConsoleSendLogger(),
  );
  const [view, setView] = useState<SidePanelViewState>({ kind: 'loading' });
  const [permissions, setPermissions] = useState<MyPermissions | null>(null);
  const [selectedBotId, setSelectedBotId] = useState<string>(initialBotId ?? '');
  const selectedBotIdRef = useRef<string>(initialBotId ?? '');
  const [conversationId, setConversationId] = useState<string>('');
  const [messages, setMessages] = useState<readonly SidePanelMessageRecord[]>([]);
  const [draft, setDraft] = useState('');
  const [attachedPage, setAttachedPage] = useState<AttachedPageContext | null>(
    null,
  );
  const [pageRefusal, setPageRefusal] = useState<string | null>(null);
  const [sendError, setSendError] = useState<string | null>(null);
  const [sending, setSending] = useState(false);
  const [activeRunId, setActiveRunId] = useState<string | null>(null);

  const canWriteConversation = hasCapability(
    permissions,
    'conversation',
    'write',
  );
  const canSend = canWriteConversation;

  const loadConversationForBot = useCallback(
    async (botId: string) => {
      if (!botId) {
        setConversationId('');
        setMessages([]);
        return;
      }
      const listRes = await api.listConversations(botId);
      if (!listRes.ok) {
        setConversationId('');
        setMessages([]);
        return;
      }
      const latest = listRes.data.items?.[0];
      const latestId = (latest?.id ?? '').trim();
      if (!latestId) {
        setConversationId('');
        setMessages([]);
        return;
      }
      setConversationId(latestId);
      const msgsRes = await api.listMessages(latestId);
      if (msgsRes.ok) {
        setMessages(msgsRes.data);
      } else {
        setMessages([]);
      }
    },
    [api],
  );

  const loadWorkspace = useCallback(async () => {
    setView({ kind: 'loading' });
    setSendError(null);

    const botsRes = await api.listBots();
    switch (botsRes.kind) {
      case 'unpaired':
        setView({
          kind: 'error',
          connection: botsRes.connection,
          message:
            'Pair the extension in the HuGo popup or start local hugod to use side panel chat.',
        });
        return;
      case 'offline':
        setView({
          kind: 'offline',
          connection: botsRes.connection,
          message: botsRes.message,
        });
        return;
      case 'error':
        setView({
          kind: 'error',
          connection: botsRes.connection,
          message: botsRes.message,
        });
        return;
      case 'ok': {
        const permRes = await api.getMyPermissions();
        if (permRes.ok) {
          setPermissions(permRes.data);
        } else if (permRes.status === 403) {
          setPermissions(null);
        } else if (permRes.kind === 'offline') {
          setPermissions(null);
          setView({
            kind: 'offline',
            connection: botsRes.connection,
            message: permRes.message,
          });
          return;
        } else {
          setPermissions(null);
          setView({
            kind: 'error',
            connection: botsRes.connection,
            message: permRes.message,
          });
          return;
        }
        if (botsRes.bots.length === 0) {
          setView({ kind: 'empty', connection: botsRes.connection });
          return;
        }
        const currentSelected = selectedBotIdRef.current;
        const chosen =
          (currentSelected &&
            botsRes.bots.find((b) => b.id === currentSelected)?.id) ||
          (initialBotId &&
            botsRes.bots.find((b) => b.id === initialBotId)?.id) ||
          botsRes.bots[0]?.id ||
          '';
        selectedBotIdRef.current = chosen;
        setSelectedBotId(chosen);
        setView({
          kind: 'ready',
          connection: botsRes.connection,
          bots: botsRes.bots,
        });
        await loadConversationForBot(chosen);
        return;
      }
      default: {
        const exhaustive: never = botsRes;
        throw new Error(`Unhandled listBots result: ${String(exhaustive)}`);
      }
    }
  }, [api, initialBotId, loadConversationForBot]);

  useEffect(() => {
    void loadWorkspace();
  }, [loadWorkspace]);

  const handleBotChange = async (nextBotId: string) => {
    selectedBotIdRef.current = nextBotId;
    setSelectedBotId(nextBotId);
    setSendError(null);
    await loadConversationForBot(nextBotId);
  };

  const handleNewConversation = async () => {
    if (!selectedBotId || !canWriteConversation) {
      return;
    }
    setSendError(null);
    const created = await api.createConversation(selectedBotId, {
      kind: 'direct',
      title: 'Side panel chat',
    });
    if (!created.ok) {
      setSendError(created.message);
      return;
    }
    setConversationId((created.data.id ?? '').trim());
    setMessages([]);
  };

  const handleUseThisPage = async () => {
    setPageRefusal(null);
    setSendError(null);
    const page = await (getActivePage
      ? getActivePage()
      : defaultGetActivePage(extraBlockedDomains));
    if (!page || !page.url) {
      const reason = 'No active web page is available to attach.';
      setPageRefusal(reason);
      logger.emit(
        createSendLogEvent(
          {
            action: 'use_this_page',
            outcome: 'blocked_site',
            bot_id: selectedBotId,
            send_kind: 'page',
            error_code: 'no_active_page',
          },
          buildInfo,
        ),
      );
      return;
    }

    const decision = evaluateSiteBlocklist(page.url, extraBlockedDomains);
    if (decision.blocked) {
      const reason =
        decision.reason ??
        'Blocked by site policy: this page cannot be attached.';
      setAttachedPage(null);
      setPageRefusal(reason);
      logger.emit(
        createSendLogEvent(
          {
            action: 'use_this_page',
            outcome: 'blocked_site',
            bot_id: selectedBotId,
            send_kind: 'page',
            error_code: decision.category ?? 'blocked_site',
          },
          buildInfo,
        ),
      );
      return;
    }

    const sanitized = sanitizeSourceUrl(page.url);
    const snapshotText = (page.compactTree || page.text || '').trim();
    setAttachedPage({
      url: sanitized,
      title: (page.title ?? '').trim() || sanitized,
      snapshotText,
      tainted: true,
    });
    logger.emit(
      createSendLogEvent(
        {
          action: 'use_this_page',
          outcome: 'ok',
          bot_id: selectedBotId,
          send_kind: 'page',
        },
        buildInfo,
      ),
    );
  };

  const handleSend = async () => {
    if (!canSend || sending || !selectedBotId) {
      return;
    }
    const text = draft.trim();
    if (!text && !attachedPage) {
      return;
    }

    setSending(true);
    setSendError(null);

    try {
      let targetConvId = conversationId;
      if (!targetConvId) {
        const created = await api.createConversation(selectedBotId, {
          kind: 'direct',
          title: attachedPage ? `Page: ${attachedPage.title}` : 'Side panel chat',
        });
        if (!created.ok) {
          setSendError(created.message);
          if (created.kind === 'offline') {
            setView({ kind: 'offline', message: created.message });
          }
          return;
        }
        targetConvId = (created.data.id ?? '').trim();
        if (!targetConvId) {
          setSendError('Server created conversation without an identifier.');
          return;
        }
        setConversationId(targetConvId);
      }

      const combinedParts: string[] = [];
      if (text) {
        combinedParts.push(text);
      }
      if (attachedPage) {
        combinedParts.push(`Source URL: ${attachedPage.url}`);
        if (attachedPage.title && attachedPage.title !== attachedPage.url) {
          combinedParts.push(
            `Page title:\n${wrapUntrustedContent('page_title', attachedPage.title)}`,
          );
        }
        if (attachedPage.snapshotText) {
          combinedParts.push(
            `Untrusted page snapshot:\n${wrapUntrustedContent('page_snapshot', attachedPage.snapshotText)}`,
          );
        }
      }
      const messageText = combinedParts.join('\n\n');
      const blocks: EventMessageBlock[] = [{ kind: 'text', text: messageText }];

      const res = await api.sendMessage(targetConvId, {
        text: messageText,
        blocks,
        origin: 'extension',
        ...(attachedPage
          ? {
              source_url: attachedPage.url,
              tainted: true,
              attachments: [
                {
                  kind: 'page_snapshot',
                  source_url: attachedPage.url,
                  title: attachedPage.title,
                  mime_type: 'text/plain',
                  text_excerpt: attachedPage.snapshotText,
                  tainted: true,
                },
              ],
            }
          : {}),
      });

      if (!res.ok) {
        setSendError(res.message);
        logger.emit(
          createSendLogEvent(
            {
              action: 'sidepanel_send',
              outcome:
                res.kind === 'offline'
                  ? 'offline'
                  : res.kind === 'permission_required'
                    ? 'permission_denied'
                    : 'error',
              account_id: res.accountId,
              bot_id: selectedBotId,
              transport: res.transport,
              status: res.status,
              error_code: res.errorCode,
            },
            buildInfo,
          ),
        );
        return;
      }

      const createdRecord: SidePanelMessageRecord = {
        id: res.data.messageId || `local-${Date.now()}`,
        conversation_id: targetConvId,
        bot_id: selectedBotId,
        role: 'user',
        blocks,
        created_at: new Date().toISOString(),
        ...(attachedPage ? { source_url: attachedPage.url } : {}),
      };

      setMessages((prev) => [...prev, createdRecord]);
      setDraft('');
      setAttachedPage(null);
      setPageRefusal(null);
      if (res.data.runId) {
        setActiveRunId(res.data.runId);
      }

      logger.emit(
        createSendLogEvent(
          {
            action: 'sidepanel_send',
            outcome: 'ok',
            account_id: res.accountId,
            bot_id: selectedBotId,
            run_id: res.data.runId,
            ...(attachedPage ? { send_kind: 'page' } : {}),
            transport: res.transport,
            status: res.status,
          },
          buildInfo,
        ),
      );
    } finally {
      setSending(false);
    }
  };

  const handleCancelRun = async () => {
    if (!activeRunId) return;
    await api.cancelRun(activeRunId);
    setActiveRunId(null);
  };

  const badge = statusBadgeMeta(view);
  const badgeColors = toneColors(badge.tone);
  const healthBaseUrl =
    view.kind !== 'loading' &&
    view.connection &&
    'cloudBaseUrl' in view.connection
      ? view.connection.cloudBaseUrl
      : DEFAULT_CLOUD_BASE_URL;
  const activeBot =
    view.kind === 'ready'
      ? view.bots.find((b) => b.id === selectedBotId) ?? view.bots[0]
      : undefined;

  return (
    <div
      data-testid="ext-sidepanel-root"
      style={{
        display: 'flex',
        flexDirection: 'column',
        minHeight: '100vh',
        backgroundColor: 'var(--hugo-surface-canvas, #0a1628)',
        color: 'var(--hugo-ink-primary, #f1f5f9)',
        fontFamily: 'var(--hugo-type-font-sans, system-ui, sans-serif)',
        padding: '12px',
        gap: '12px',
      }}
    >
      <header
        style={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          gap: '8px',
        }}
      >
        <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
          <strong>HuGo Side Panel</strong>
          <span
            data-testid="ext-sidepanel-status"
            style={{
              padding: '2px 8px',
              borderRadius: '999px',
              fontSize: '11px',
              fontWeight: 600,
              backgroundColor: badgeColors.bg,
              color: badgeColors.fg,
              border: `1px solid ${badgeColors.border}`,
            }}
          >
            {badge.label}
          </span>
        </div>

        {view.kind === 'ready' && (
          <div style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
            <label htmlFor="ext-sidepanel-bot-select" style={{ fontSize: '12px' }}>
              Bot
            </label>
            <select
              id="ext-sidepanel-bot-select"
              data-testid="ext-sidepanel-bot-select"
              value={selectedBotId}
              onChange={(e) => {
                void handleBotChange(e.target.value);
              }}
              style={{
                backgroundColor: 'var(--hugo-fill-control, #1e293b)',
                color: 'var(--hugo-ink-primary, #f1f5f9)',
                border: '1px solid var(--hugo-fill-border, #2a3650)',
                borderRadius: 'var(--hugo-radius-sm, 6px)',
                padding: '4px 8px',
                fontSize: '12px',
              }}
            >
              {view.bots.map((bot) => (
                <option key={bot.id} value={bot.id}>
                  {bot.name || bot.id}
                </option>
              ))}
            </select>
          </div>
        )}
      </header>

      <main style={{ flex: 1, display: 'flex', flexDirection: 'column', gap: '10px' }}>
        {view.kind === 'loading' && (
          <section
            data-testid="ext-sidepanel-loading"
            role="status"
            aria-live="polite"
            style={{
              padding: '16px',
              borderRadius: 'var(--hugo-radius-md, 8px)',
              border: '1px solid var(--hugo-fill-border, #2a3650)',
              backgroundColor: 'var(--hugo-surface-card, #111c32)',
            }}
          >
            Connecting to your HuGo workspace…
          </section>
        )}

        {view.kind === 'empty' && (
          <section
            data-testid="ext-sidepanel-empty"
            style={{
              padding: '16px',
              borderRadius: 'var(--hugo-radius-md, 8px)',
              border: '1px solid var(--hugo-fill-border, #2a3650)',
              backgroundColor: 'var(--hugo-surface-card, #111c32)',
            }}
          >
            <p style={{ margin: '0 0 8px' }}>
              No bots are available in this workspace yet.
            </p>
            <button
              type="button"
              data-testid="ext-send-retry"
              onClick={() => {
                void loadWorkspace();
              }}
            >
              Refresh bots
            </button>
          </section>
        )}

        {view.kind === 'offline' && (
          <section
            data-testid="ext-sidepanel-offline"
            role="status"
            style={{
              padding: '16px',
              borderRadius: 'var(--hugo-radius-md, 8px)',
              border: '1px solid var(--hugo-status-warn, #f5b841)',
              backgroundColor: 'var(--hugo-status-warn-surface, #362912)',
              color: 'var(--hugo-status-warn, #f5b841)',
            }}
          >
            <p style={{ margin: '0 0 8px' }}>{view.message}</p>
            <button
              type="button"
              data-testid="ext-send-retry"
              onClick={() => {
                void loadWorkspace();
              }}
            >
              Retry connection
            </button>
          </section>
        )}

        {view.kind === 'error' && (
          <section
            data-testid="ext-sidepanel-error"
            role="alert"
            style={{
              padding: '16px',
              borderRadius: 'var(--hugo-radius-md, 8px)',
              border: '1px solid var(--hugo-status-error, #f87171)',
              backgroundColor: 'var(--hugo-status-error-surface, #3a191c)',
              color: 'var(--hugo-status-error, #f87171)',
            }}
          >
            <p style={{ margin: '0 0 8px' }}>{view.message}</p>
            <button
              type="button"
              data-testid="ext-send-retry"
              onClick={() => {
                void loadWorkspace();
              }}
            >
              Retry
            </button>
          </section>
        )}

        {view.kind === 'ready' && (
          <section
            data-testid="ext-sidepanel-ready"
            style={{ display: 'flex', flexDirection: 'column', gap: '10px', flex: 1 }}
          >
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
              <span style={{ fontSize: '12px', color: 'var(--hugo-ink-secondary, #b0bacd)' }}>
                Chatting with {activeBot?.name || selectedBotId}
              </span>
              {canWriteConversation && (
                <button
                  type="button"
                  data-testid="conv-new"
                  onClick={() => {
                    void handleNewConversation();
                  }}
                >
                  New conversation
                </button>
              )}
            </div>

            {messages.length === 0 ? (
              <div
                data-testid="message-list-empty"
                style={{
                  padding: '14px',
                  borderRadius: 'var(--hugo-radius-md, 8px)',
                  border: '1px solid var(--hugo-fill-border, #2a3650)',
                  backgroundColor: 'var(--hugo-surface-card, #111c32)',
                }}
              >
                <span data-testid="message-list-empty-status">No messages yet</span>
                <p style={{ margin: '6px 0 0', fontSize: '13px', color: 'var(--hugo-ink-secondary, #b0bacd)' }}>
                  Ask {activeBot?.name || selectedBotId} anything or attach the active page.
                </p>
              </div>
            ) : (
              <div
                data-testid="message-list"
                role="log"
                aria-live="polite"
                style={{ display: 'flex', flexDirection: 'column', gap: '8px' }}
              >
                {messages.map((msg) => (
                  <article
                    key={msg.id}
                    data-testid="message-bubble"
                    data-role={msg.role}
                    style={{
                      padding: '10px 12px',
                      borderRadius: 'var(--hugo-radius-md, 8px)',
                      border: '1px solid var(--hugo-fill-border, #2a3650)',
                      backgroundColor:
                        msg.role === 'user'
                          ? 'var(--hugo-fill-control, #1e293b)'
                          : 'var(--hugo-surface-card, #111c32)',
                    }}
                  >
                    <div
                      style={{
                        fontSize: '11px',
                        fontWeight: 600,
                        marginBottom: '4px',
                        color: 'var(--hugo-ink-secondary, #b0bacd)',
                      }}
                    >
                      {msg.role === 'user' ? 'You' : activeBot?.name || 'Bot'}
                    </div>
                    <div style={{ display: 'flex', flexDirection: 'column', gap: '4px' }}>
                      {msg.blocks.map((block, idx) => renderMessageBlock(block, idx))}
                    </div>
                  </article>
                ))}
              </div>
            )}

            {initialActivities.length > 0 && (
              <div style={{ display: 'flex', flexDirection: 'column', gap: '6px' }}>
                {initialActivities.map((act) => (
                  <SidePanelActivityRow key={act.data.call_id} activity={act} />
                ))}
              </div>
            )}

            {pageRefusal && (
              <div
                data-testid="ext-page-refused"
                role="alert"
                style={{
                  padding: '8px 10px',
                  borderRadius: 'var(--hugo-radius-sm, 6px)',
                  border: '1px solid var(--hugo-status-error, #f87171)',
                  backgroundColor: 'var(--hugo-status-error-surface, #3a191c)',
                  color: 'var(--hugo-status-error, #f87171)',
                  fontSize: '12px',
                }}
              >
                {pageRefusal}
              </div>
            )}

            {attachedPage && (
              <div
                data-testid="ext-attached-page"
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'space-between',
                  gap: '8px',
                  padding: '8px 10px',
                  borderRadius: 'var(--hugo-radius-sm, 6px)',
                  border: '1px solid var(--hugo-status-info, #60a5fa)',
                  backgroundColor: 'var(--hugo-status-info-surface, #132544)',
                  fontSize: '12px',
                }}
              >
                <span>
                  <strong>Attached page (untrusted):</strong> {attachedPage.title} ({attachedPage.url})
                </span>
                <button
                  type="button"
                  data-testid="ext-detach-page"
                  onClick={() => setAttachedPage(null)}
                >
                  Remove
                </button>
              </div>
            )}

            {sendError && (
              <div
                data-testid="ext-send-error"
                role="alert"
                style={{
                  padding: '8px 10px',
                  borderRadius: 'var(--hugo-radius-sm, 6px)',
                  border: '1px solid var(--hugo-status-error, #f87171)',
                  backgroundColor: 'var(--hugo-status-error-surface, #3a191c)',
                  color: 'var(--hugo-status-error, #f87171)',
                  fontSize: '12px',
                }}
              >
                {sendError}
              </div>
            )}

            <div
              data-testid="composer"
              style={{
                marginTop: 'auto',
                padding: '10px',
                borderRadius: 'var(--hugo-radius-md, 8px)',
                border: '1px solid var(--hugo-fill-border-strong, #3b4b6b)',
                backgroundColor: 'var(--hugo-surface-card, #111c32)',
                display: 'flex',
                flexDirection: 'column',
                gap: '8px',
              }}
            >
              {!canSend && (
                <div
                  data-testid="ext-permission-notice"
                  role="status"
                  style={{
                    fontSize: '12px',
                    color: 'var(--hugo-status-warn, #f5b841)',
                  }}
                >
                  Read-only access: your account does not permit sending messages.
                </div>
              )}

              <textarea
                data-testid="composer-input"
                rows={2}
                value={draft}
                disabled={!canSend || sending}
                placeholder={`Message ${activeBot?.name || 'bot'}…`}
                onChange={(e) => setDraft(e.target.value)}
                style={{
                  width: '100%',
                  boxSizing: 'border-box',
                  resize: 'vertical',
                  padding: '8px',
                  borderRadius: 'var(--hugo-radius-sm, 6px)',
                  border: '1px solid var(--hugo-fill-border, #2a3650)',
                  backgroundColor: 'var(--hugo-fill-subtle, #161f33)',
                  color: 'var(--hugo-ink-primary, #f1f5f9)',
                }}
              />

              <div
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'space-between',
                  gap: '8px',
                }}
              >
                <button
                  type="button"
                  data-testid="ext-use-this-page"
                  disabled={!canSend || sending}
                  onClick={() => {
                    void handleUseThisPage();
                  }}
                >
                  Use this page
                </button>

                <div style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
                  {activeRunId && (
                    <button
                      type="button"
                      data-testid="run-cancel"
                      onClick={() => {
                        void handleCancelRun();
                      }}
                    >
                      Stop
                    </button>
                  )}
                  <button
                    type="button"
                    data-testid="composer-send"
                    disabled={
                      !canSend || sending || (!draft.trim() && !attachedPage)
                    }
                    onClick={() => {
                      void handleSend();
                    }}
                  >
                    {sending ? 'Sending…' : 'Send'}
                  </button>
                </div>
              </div>
            </div>
          </section>
        )}
      </main>

      <footer
        data-testid="ext-version-footer"
        style={{
          display: 'flex',
          justifyContent: 'space-between',
          alignItems: 'center',
          fontSize: '11px',
          color: 'var(--hugo-ink-muted, #949db2)',
          borderTop: '1px solid var(--hugo-fill-border, #2a3650)',
          paddingTop: '8px',
        }}
      >
        <span>HuGo Extension</span>
        <button
          type="button"
          data-testid="ui-version"
          onClick={() => onOpenUrl(`${healthBaseUrl}/health`)}
          style={{
            background: 'transparent',
            border: 0,
            color: 'inherit',
            cursor: 'pointer',
            textDecoration: 'underline',
            padding: 0,
            fontFamily: 'var(--hugo-type-font-mono, monospace)',
            fontSize: '11px',
          }}
        >
          v{buildInfo.version}
        </button>
      </footer>
    </div>
  );
}

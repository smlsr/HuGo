import type { EventMessageBlock } from '@hugo/api-client-ts';
import type { Bot } from '../core/connection.ts';
import {
  evaluateSiteBlocklist,
  sanitizeSourceUrl,
  type SiteBlockCategory,
} from './blocklist.ts';
import {
  type ExtensionApiClient,
  generateIdempotencyKey,
} from './client.ts';
import {
  ConsoleSendLogger,
  createSendLogEvent,
  type ExtSendLogger,
  type SendKind,
} from './logging.ts';

export const CONTEXT_MENU_ROOT_ID = 'hugo-send-root';
export const CONTEXT_MENU_BOT_PREFIX = 'hugo-send-bot:';
export const CONTEXT_MENU_SCREENSHOT_PREFIX = 'hugo-send-screenshot:';

export interface SendAttachment {
  readonly kind: 'page_snapshot' | 'selection' | 'link' | 'image' | 'screenshot';
  readonly source_url: string;
  readonly title?: string;
  readonly mime_type: string;
  readonly url?: string;
  readonly alt?: string;
  readonly blob_sha256?: string;
  readonly data_url?: string;
  readonly text_excerpt?: string;
  readonly tainted: true;
}

export interface SendToBotRequest {
  readonly kind: SendKind;
  readonly botId: string;
  readonly botName?: string;
  readonly conversationId?: string;
  readonly sourceUrl: string;
  readonly pageTitle?: string;
  readonly selectionText?: string;
  readonly pageText?: string;
  readonly linkUrl?: string;
  readonly linkText?: string;
  readonly imageUrl?: string;
  readonly imageAlt?: string;
  readonly screenshotDataUrl?: string;
  readonly screenshotMimeType?: string;
  readonly note?: string;
  readonly extraBlockedDomains?: readonly string[];
  readonly idempotencyKey?: string;
}

export type SendToBotResult =
  | {
      readonly ok: true;
      readonly kind: 'sent';
      readonly sendKind: SendKind;
      readonly botId: string;
      readonly conversationId: string;
      readonly messageId: string;
      readonly runId: string;
      readonly sourceUrl: string;
      readonly blocks: readonly EventMessageBlock[];
      readonly attachments: readonly SendAttachment[];
    }
  | {
      readonly ok: false;
      readonly kind: 'blocked';
      readonly sendKind: SendKind;
      readonly category: SiteBlockCategory;
      readonly pattern?: string;
      readonly reason: string;
    }
  | {
      readonly ok: false;
      readonly kind: 'unpaired' | 'offline' | 'permission_required' | 'error';
      readonly sendKind: SendKind;
      readonly status?: number;
      readonly reason: string;
      readonly errorCode?: string;
    };

export interface ContextMenuItemSpec {
  readonly id: string;
  readonly parentId?: string;
  readonly title: string;
  readonly contexts: readonly ('page' | 'selection' | 'link' | 'image' | 'action')[];
}

export interface ChromeContextMenusLike {
  removeAll(callback?: () => void): void | Promise<void>;
  create(properties: {
    id: string;
    parentId?: string;
    title: string;
    contexts: string[];
  }): void;
}

export interface ContextMenuClickInfoLike {
  readonly menuItemId: string | number;
  readonly selectionText?: string;
  readonly linkUrl?: string;
  readonly srcUrl?: string;
  readonly mediaType?: string;
  readonly pageUrl?: string;
}

export interface ActiveTabLike {
  readonly id?: number;
  readonly windowId?: number;
  readonly url?: string;
  readonly title?: string;
}

export interface ScreenshotCaptureApi {
  captureVisibleTab(
    windowId?: number,
    options?: { format?: 'png' | 'jpeg' },
  ): Promise<string>;
}

const MAX_EXCERPT_CHARS = 8000;

function clampText(text: string | undefined, maxLen = MAX_EXCERPT_CHARS): string {
  const cleaned = (text ?? '').trim();
  if (cleaned.length <= maxLen) {
    return cleaned;
  }
  return `${cleaned.slice(0, maxLen)}…`;
}

async function computeSha256Hex(input: string): Promise<string | undefined> {
  const subtle = globalThis.crypto?.subtle;
  if (!subtle) {
    return undefined;
  }
  try {
    const encoded = new TextEncoder().encode(input);
    const digest = await subtle.digest('SHA-256', encoded);
    return Array.from(new Uint8Array(digest))
      .map((b) => b.toString(16).padStart(2, '0'))
      .join('');
  } catch {
    return undefined;
  }
}

export function buildContextMenuSpecs(
  bots: readonly Bot[],
): readonly ContextMenuItemSpec[] {
  const specs: ContextMenuItemSpec[] = [
    {
      id: CONTEXT_MENU_ROOT_ID,
      title: 'Send to HUGO',
      contexts: ['page', 'selection', 'link', 'image'],
    },
  ];

  for (const bot of bots) {
    const botId = (bot.id ?? '').trim();
    if (!botId) continue;
    const label = (bot.name || botId).trim();
    specs.push({
      id: `${CONTEXT_MENU_BOT_PREFIX}${botId}`,
      parentId: CONTEXT_MENU_ROOT_ID,
      title: `Send to ${label}`,
      contexts: ['page', 'selection', 'link', 'image'],
    });
    specs.push({
      id: `${CONTEXT_MENU_SCREENSHOT_PREFIX}${botId}`,
      parentId: CONTEXT_MENU_ROOT_ID,
      title: `Send screenshot to ${label}`,
      contexts: ['page', 'action'],
    });
  }

  return specs;
}

export async function registerSendContextMenus(
  menusApi: ChromeContextMenusLike | undefined,
  bots: readonly Bot[],
): Promise<readonly ContextMenuItemSpec[]> {
  const specs = buildContextMenuSpecs(bots);
  if (!menusApi) {
    return specs;
  }
  await new Promise<void>((resolve) => {
    const maybePromise = menusApi.removeAll(() => resolve());
    if (maybePromise && typeof (maybePromise as Promise<void>).then === 'function') {
      void (maybePromise as Promise<void>).then(() => resolve());
    }
  });
  for (const spec of specs) {
    menusApi.create({
      id: spec.id,
      ...(spec.parentId ? { parentId: spec.parentId } : {}),
      title: spec.title,
      contexts: [...spec.contexts],
    });
  }
  return specs;
}

export function parseSendMenuItemId(
  menuItemId: string | number,
): { readonly botId: string; readonly forceScreenshot: boolean } | undefined {
  const id = String(menuItemId);
  if (id.startsWith(CONTEXT_MENU_BOT_PREFIX)) {
    const botId = id.slice(CONTEXT_MENU_BOT_PREFIX.length).trim();
    return botId ? { botId, forceScreenshot: false } : undefined;
  }
  if (id.startsWith(CONTEXT_MENU_SCREENSHOT_PREFIX)) {
    const botId = id.slice(CONTEXT_MENU_SCREENSHOT_PREFIX.length).trim();
    return botId ? { botId, forceScreenshot: true } : undefined;
  }
  return undefined;
}

export function inferSendKindFromContextClick(
  info: ContextMenuClickInfoLike,
  forceScreenshot = false,
): SendKind {
  if (forceScreenshot) {
    return 'screenshot';
  }
  if (info.selectionText && info.selectionText.trim() !== '') {
    return 'selection';
  }
  if (info.mediaType === 'image' && info.srcUrl) {
    return 'image';
  }
  if (info.linkUrl && info.linkUrl.trim() !== '') {
    return 'link';
  }
  return 'page';
}

export function buildSendMessagePayload(
  request: SendToBotRequest,
  sanitizedSourceUrl: string,
  screenshotBlobSha?: string,
): {
  readonly text: string;
  readonly blocks: readonly EventMessageBlock[];
  readonly attachments: readonly SendAttachment[];
  readonly conversationTitle: string;
} {
  const title = (request.pageTitle ?? '').trim();
  const note = clampText(request.note, 2000);
  const blocks: EventMessageBlock[] = [];
  const attachments: SendAttachment[] = [];

  let header = '';
  switch (request.kind) {
    case 'page': {
      const excerpt = clampText(request.pageText);
      header = [
        `Sent page from browser: ${title || sanitizedSourceUrl}`,
        `Source URL: ${sanitizedSourceUrl}`,
        note ? `Note: ${note}` : '',
        excerpt ? `\nUntrusted page content:\n${excerpt}` : '',
      ]
        .filter(Boolean)
        .join('\n');
      blocks.push({ kind: 'text', text: header });
      attachments.push({
        kind: 'page_snapshot',
        source_url: sanitizedSourceUrl,
        ...(title ? { title } : {}),
        mime_type: 'text/plain',
        ...(excerpt ? { text_excerpt: excerpt } : {}),
        tainted: true,
      });
      break;
    }
    case 'selection': {
      const selection = clampText(request.selectionText);
      header = [
        `Sent selection from ${title || sanitizedSourceUrl}`,
        `Source URL: ${sanitizedSourceUrl}`,
        note ? `Note: ${note}` : '',
        selection ? `\nSelected text:\n${selection}` : '',
      ]
        .filter(Boolean)
        .join('\n');
      blocks.push({ kind: 'text', text: header });
      attachments.push({
        kind: 'selection',
        source_url: sanitizedSourceUrl,
        ...(title ? { title } : {}),
        mime_type: 'text/plain',
        text_excerpt: selection,
        tainted: true,
      });
      break;
    }
    case 'link': {
      const linkUrl = sanitizeSourceUrl(request.linkUrl ?? '');
      const linkText = clampText(request.linkText, 512);
      header = [
        `Sent link from ${title || sanitizedSourceUrl}`,
        `Source URL: ${sanitizedSourceUrl}`,
        `Link URL: ${linkUrl}`,
        linkText ? `Link text: ${linkText}` : '',
        note ? `Note: ${note}` : '',
      ]
        .filter(Boolean)
        .join('\n');
      blocks.push({ kind: 'text', text: header });
      attachments.push({
        kind: 'link',
        source_url: sanitizedSourceUrl,
        ...(title ? { title } : {}),
        mime_type: 'text/uri-list',
        url: linkUrl,
        ...(linkText ? { text_excerpt: linkText } : {}),
        tainted: true,
      });
      break;
    }
    case 'image': {
      const imageUrl = sanitizeSourceUrl(request.imageUrl ?? '');
      const imageAlt = clampText(request.imageAlt, 512);
      header = [
        `Sent image from ${title || sanitizedSourceUrl}`,
        `Source URL: ${sanitizedSourceUrl}`,
        `Image URL: ${imageUrl}`,
        imageAlt ? `Alt text: ${imageAlt}` : '',
        note ? `Note: ${note}` : '',
      ]
        .filter(Boolean)
        .join('\n');
      blocks.push({ kind: 'text', text: header });
      blocks.push({
        kind: 'image',
        ref: imageUrl,
        mime_type: 'image/*',
      });
      attachments.push({
        kind: 'image',
        source_url: sanitizedSourceUrl,
        ...(title ? { title } : {}),
        mime_type: 'image/*',
        url: imageUrl,
        ...(imageAlt ? { alt: imageAlt } : {}),
        tainted: true,
      });
      break;
    }
    case 'screenshot': {
      const mimeType = request.screenshotMimeType || 'image/png';
      const ref = screenshotBlobSha
        ? `blob:${screenshotBlobSha}`
        : request.screenshotDataUrl || sanitizedSourceUrl;
      header = [
        `Sent screenshot of ${title || sanitizedSourceUrl}`,
        `Source URL: ${sanitizedSourceUrl}`,
        note ? `Note: ${note}` : '',
      ]
        .filter(Boolean)
        .join('\n');
      blocks.push({ kind: 'text', text: header });
      blocks.push({
        kind: 'image',
        ref,
        mime_type: mimeType,
      });
      attachments.push({
        kind: 'screenshot',
        source_url: sanitizedSourceUrl,
        ...(title ? { title } : {}),
        mime_type: mimeType,
        ...(screenshotBlobSha ? { blob_sha256: screenshotBlobSha } : {}),
        ...(request.screenshotDataUrl
          ? { data_url: request.screenshotDataUrl }
          : {}),
        tainted: true,
      });
      break;
    }
    default: {
      const exhaustive: never = request.kind;
      throw new Error(`Unsupported send kind: ${String(exhaustive)}`);
    }
  }

  const conversationTitle = title
    ? `Browser: ${title.slice(0, 120)}`
    : `Browser: ${request.kind}`;

  return {
    text: header,
    blocks,
    attachments,
    conversationTitle,
  };
}

/**
 * Validates site policy, prepares attachments (including optional blob upload
 * for screenshots), resolves/creates a bot conversation, and posts the message
 * to the chosen bot with an `Idempotency-Key` and structured `ext.ext_send` log.
 */
export async function sendToBot(
  api: ExtensionApiClient,
  request: SendToBotRequest,
  logger: ExtSendLogger = new ConsoleSendLogger(),
): Promise<SendToBotResult> {
  const buildInfo = api.getBuildInfo();

  const sourceDecision = evaluateSiteBlocklist(
    request.sourceUrl,
    request.extraBlockedDomains,
  );
  if (sourceDecision.blocked) {
    logger.emit(
      createSendLogEvent(
        {
          action: 'send_to_bot',
          outcome: 'blocked_site',
          bot_id: request.botId,
          send_kind: request.kind,
          error_code: sourceDecision.category ?? 'blocked_site',
        },
        buildInfo,
      ),
    );
    return {
      ok: false,
      kind: 'blocked',
      sendKind: request.kind,
      category: sourceDecision.category ?? 'invalid_url',
      ...(sourceDecision.pattern ? { pattern: sourceDecision.pattern } : {}),
      reason:
        sourceDecision.reason ??
        'Blocked by site policy: this page cannot be sent to HUGO.',
    };
  }

  if (request.kind === 'link' && request.linkUrl) {
    const linkDecision = evaluateSiteBlocklist(
      request.linkUrl,
      request.extraBlockedDomains,
    );
    if (linkDecision.blocked) {
      logger.emit(
        createSendLogEvent(
          {
            action: 'send_to_bot',
            outcome: 'blocked_site',
            bot_id: request.botId,
            send_kind: request.kind,
            error_code: linkDecision.category ?? 'blocked_site',
          },
          buildInfo,
        ),
      );
      return {
        ok: false,
        kind: 'blocked',
        sendKind: request.kind,
        category: linkDecision.category ?? 'invalid_url',
        ...(linkDecision.pattern ? { pattern: linkDecision.pattern } : {}),
        reason:
          linkDecision.reason ??
          'Blocked by site policy: target link cannot be sent to HUGO.',
      };
    }
  }

  if (request.kind === 'image' && request.imageUrl) {
    const imageDecision = evaluateSiteBlocklist(
      request.imageUrl,
      request.extraBlockedDomains,
    );
    if (imageDecision.blocked) {
      logger.emit(
        createSendLogEvent(
          {
            action: 'send_to_bot',
            outcome: 'blocked_site',
            bot_id: request.botId,
            send_kind: request.kind,
            error_code: imageDecision.category ?? 'blocked_site',
          },
          buildInfo,
        ),
      );
      return {
        ok: false,
        kind: 'blocked',
        sendKind: request.kind,
        category: imageDecision.category ?? 'invalid_url',
        ...(imageDecision.pattern ? { pattern: imageDecision.pattern } : {}),
        reason:
          imageDecision.reason ??
          'Blocked by site policy: target image cannot be sent to HUGO.',
      };
    }
  }

  const sanitizedSourceUrl = sanitizeSourceUrl(request.sourceUrl);

  let screenshotBlobSha: string | undefined;
  if (request.kind === 'screenshot' && request.screenshotDataUrl) {
    const sha = await computeSha256Hex(request.screenshotDataUrl);
    if (sha) {
      const uploadRes = await api.createBlobUpload({
        sha256: sha,
        size_bytes: request.screenshotDataUrl.length,
        mime_type: request.screenshotMimeType || 'image/png',
      });
      if (uploadRes.ok) {
        screenshotBlobSha = uploadRes.data?.sha256 || sha;
      }
    }
  }

  const built = buildSendMessagePayload(
    request,
    sanitizedSourceUrl,
    screenshotBlobSha,
  );

  let conversationId = (request.conversationId ?? '').trim();
  if (!conversationId) {
    const created = await api.createConversation(request.botId, {
      kind: 'direct',
      title: built.conversationTitle,
    });
    if (!created.ok) {
      const outcome =
        created.kind === 'unpaired'
          ? 'unpaired'
          : created.kind === 'offline'
            ? 'offline'
            : created.kind === 'permission_required'
              ? 'permission_denied'
              : 'error';
      logger.emit(
        createSendLogEvent(
          {
            action: 'send_to_bot',
            outcome,
            account_id: created.accountId,
            bot_id: request.botId,
            send_kind: request.kind,
            transport: created.transport,
            status: created.status,
            error_code: created.errorCode,
          },
          buildInfo,
        ),
      );
      return {
        ok: false,
        kind: created.kind,
        sendKind: request.kind,
        ...(created.status !== undefined ? { status: created.status } : {}),
        reason: created.message,
        ...(created.errorCode ? { errorCode: created.errorCode } : {}),
      };
    }
    conversationId = (created.data.id ?? '').trim();
    if (!conversationId) {
      return {
        ok: false,
        kind: 'error',
        sendKind: request.kind,
        reason: 'Server created conversation without an identifier.',
        errorCode: 'missing_conversation_id',
      };
    }
  }

  const sendRes = await api.sendMessage(
    conversationId,
    {
      text: built.text,
      blocks: built.blocks,
      origin: 'extension',
      source_url: sanitizedSourceUrl,
      tainted: true,
      attachments: built.attachments.map((att) => ({ ...att })),
    },
    request.idempotencyKey ?? generateIdempotencyKey(`ext-send-${request.kind}`),
  );

  if (!sendRes.ok) {
    const outcome =
      sendRes.kind === 'unpaired'
        ? 'unpaired'
        : sendRes.kind === 'offline'
          ? 'offline'
          : sendRes.kind === 'permission_required'
            ? 'permission_denied'
            : 'error';
    logger.emit(
      createSendLogEvent(
        {
          action: 'send_to_bot',
          outcome,
          account_id: sendRes.accountId,
          bot_id: request.botId,
          send_kind: request.kind,
          transport: sendRes.transport,
          status: sendRes.status,
          error_code: sendRes.errorCode,
        },
        buildInfo,
      ),
    );
    return {
      ok: false,
      kind: sendRes.kind,
      sendKind: request.kind,
      ...(sendRes.status !== undefined ? { status: sendRes.status } : {}),
      reason: sendRes.message,
      ...(sendRes.errorCode ? { errorCode: sendRes.errorCode } : {}),
    };
  }

  logger.emit(
    createSendLogEvent(
      {
        action: 'send_to_bot',
        outcome: 'ok',
        account_id: sendRes.accountId,
        bot_id: request.botId,
        run_id: sendRes.data.runId,
        send_kind: request.kind,
        transport: sendRes.transport,
        status: sendRes.status,
      },
      buildInfo,
    ),
  );

  return {
    ok: true,
    kind: 'sent',
    sendKind: request.kind,
    botId: request.botId,
    conversationId,
    messageId: sendRes.data.messageId,
    runId: sendRes.data.runId,
    sourceUrl: sanitizedSourceUrl,
    blocks: built.blocks,
    attachments: built.attachments,
  };
}

export async function handleContextMenuSend(
  info: ContextMenuClickInfoLike,
  tab: ActiveTabLike | undefined,
  deps: {
    readonly api: ExtensionApiClient;
    readonly logger?: ExtSendLogger;
    readonly screenshotCapture?: ScreenshotCaptureApi;
    readonly readPageText?: (tabId: number) => Promise<string>;
    readonly extraBlockedDomains?: readonly string[];
  },
): Promise<SendToBotResult | undefined> {
  const parsed = parseSendMenuItemId(info.menuItemId);
  if (!parsed) {
    return undefined;
  }

  const sourceUrl = info.pageUrl || tab?.url || '';
  const sendKind = inferSendKindFromContextClick(info, parsed.forceScreenshot);

  let screenshotDataUrl: string | undefined;
  if (sendKind === 'screenshot') {
    const decision = evaluateSiteBlocklist(sourceUrl, deps.extraBlockedDomains);
    if (decision.blocked) {
      return sendToBot(
        deps.api,
        {
          kind: 'screenshot',
          botId: parsed.botId,
          sourceUrl,
          pageTitle: tab?.title,
          extraBlockedDomains: deps.extraBlockedDomains,
        },
        deps.logger,
      );
    }
    if (deps.screenshotCapture) {
      screenshotDataUrl = await deps.screenshotCapture.captureVisibleTab(
        tab?.windowId,
        { format: 'png' },
      );
    }
  }

  let pageText: string | undefined;
  if (sendKind === 'page' && tab?.id !== undefined && deps.readPageText) {
    const decision = evaluateSiteBlocklist(sourceUrl, deps.extraBlockedDomains);
    if (!decision.blocked) {
      pageText = await deps.readPageText(tab.id).catch(() => '');
    }
  }

  return sendToBot(
    deps.api,
    {
      kind: sendKind,
      botId: parsed.botId,
      sourceUrl,
      pageTitle: tab?.title,
      ...(info.selectionText ? { selectionText: info.selectionText } : {}),
      ...(pageText ? { pageText } : {}),
      ...(info.linkUrl ? { linkUrl: info.linkUrl } : {}),
      ...(info.srcUrl ? { imageUrl: info.srcUrl } : {}),
      ...(screenshotDataUrl ? { screenshotDataUrl } : {}),
      extraBlockedDomains: deps.extraBlockedDomains,
    },
    deps.logger,
  );
}

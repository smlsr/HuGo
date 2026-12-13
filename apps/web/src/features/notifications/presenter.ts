import {
  sanitizeActionUrl,
  sanitizeMediaUrl,
  type NotificationMessage,
} from './api';

export interface RichNotificationOptions extends NotificationOptions {
  image?: string;
}

export interface BrowserNotificationConstructor {
  readonly permission: NotificationPermission;
  requestPermission?: () => Promise<NotificationPermission>;
  new (title: string, options?: RichNotificationOptions): {
    onclick: ((this: unknown, ev: Event) => unknown) | null;
    close?: () => void;
  };
}

export interface PresentNotificationResult {
  presented: boolean;
  reason?: 'unsupported' | 'permission_denied' | 'invalid_payload';
  actionUrl?: string;
}

/**
 * Presents a rich universal notification using the browser Web Notification API
 * (`title`, `body`, sanitized `icon_url`, `image_url`, and click deep-link to
 * sanitized `action_url`). Strictly enforces HTTPS/hugo:// URL safety.
 */
export function presentBrowserNotification(
  message: Pick<
    NotificationMessage,
    'id' | 'title' | 'body' | 'icon_url' | 'image_url' | 'action_url' | 'priority' | 'category'
  >,
  opts?: {
    notificationApi?: BrowserNotificationConstructor;
    onNavigate?: (url: string) => void;
  },
): PresentNotificationResult {
  const title = message.title.trim();
  const body = message.body.trim();
  if (!title || !body) {
    return { presented: false, reason: 'invalid_payload' };
  }

  const NotifCtor =
    opts?.notificationApi ??
    (typeof globalThis !== 'undefined' && 'Notification' in globalThis
      ? (globalThis.Notification as unknown as BrowserNotificationConstructor)
      : undefined);

  if (!NotifCtor) {
    return { presented: false, reason: 'unsupported' };
  }
  if (NotifCtor.permission !== 'granted') {
    return { presented: false, reason: 'permission_denied' };
  }

  const icon = sanitizeMediaUrl(message.icon_url);
  const image = sanitizeMediaUrl(message.image_url);
  const actionUrl = sanitizeActionUrl(message.action_url);

  const notifOptions: RichNotificationOptions = {
    body,
    tag: message.id,
    requireInteraction: message.priority === 'urgent',
    data: {
      notificationId: message.id,
      category: message.category,
      actionUrl,
    },
  };
  if (icon) {
    notifOptions.icon = icon;
  }
  if (image) {
    notifOptions.image = image;
  }

  const instance = new NotifCtor(title, notifOptions);
  if (actionUrl && opts?.onNavigate) {
    const navigate = opts.onNavigate;
    instance.onclick = () => {
      navigate(actionUrl);
    };
  }

  return { presented: true, actionUrl };
}

export async function requestWebNotificationPermission(
  notificationApi?: BrowserNotificationConstructor,
): Promise<NotificationPermission> {
  const NotifCtor =
    notificationApi ??
    (typeof globalThis !== 'undefined' && 'Notification' in globalThis
      ? (globalThis.Notification as unknown as BrowserNotificationConstructor)
      : undefined);

  if (!NotifCtor) {
    return 'denied';
  }
  if (NotifCtor.permission === 'granted' || !NotifCtor.requestPermission) {
    return NotifCtor.permission;
  }
  return NotifCtor.requestPermission();
}

import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import {
  NotificationCenter,
  isHumanNotificationEndpoint,
  presentBrowserNotification,
  sanitizeActionUrl,
  sanitizeMediaUrl,
  type BrowserNotificationConstructor,
  type NotificationEndpoint,
  type NotificationMessage,
} from '../index';

const sampleNotification: NotificationMessage = {
  id: '01J00000000000000000000501',
  scope: 'account',
  user_id: '01J00000000000000000000001',
  title: 'Companion re-authorization required',
  body: 'Atlas Companion Box token expired. Tap to approve re-auth.',
  icon_url: 'https://hugo.localtest.me/assets/icons/reauth.png',
  image_url: 'https://hugo.localtest.me/assets/cards/atlas.png',
  action_url: 'hugo://settings/profile?reauth=1',
  priority: 'urgent',
  category: 'reauth',
  delivered_count: 5,
  failed_count: 0,
  skipped_companion_count: 1,
  created_at: '2026-12-12T12:00:00Z',
};

const sampleEndpoints: NotificationEndpoint[] = [
  {
    device_id: '01J00000000000000000000101',
    device_name: 'Acme MacBook Pro',
    endpoint_kind: 'macos',
    eligible_for_notifications: true,
    push_registered: true,
  },
  {
    device_id: '01J00000000000000000000105',
    device_name: 'Atlas box',
    endpoint_kind: 'companion',
    eligible_for_notifications: false,
    push_registered: false,
  },
];

describe('Web universal notifications (CAP-NOTIFY-UNIVERSAL)', () => {
  it('enforces human-endpoint classification and URL sanitization', () => {
    expect(isHumanNotificationEndpoint('ios')).toBe(true);
    expect(isHumanNotificationEndpoint('macos')).toBe(true);
    expect(isHumanNotificationEndpoint('windows')).toBe(true);
    expect(isHumanNotificationEndpoint('android')).toBe(true);
    expect(isHumanNotificationEndpoint('web')).toBe(true);
    expect(isHumanNotificationEndpoint('companion')).toBe(false);

    expect(sanitizeMediaUrl('https://hugo.localtest.me/icon.png')).toBe(
      'https://hugo.localtest.me/icon.png',
    );
    expect(sanitizeMediaUrl('javascript:alert(1)')).toBeUndefined();
    expect(sanitizeMediaUrl('data:image/png;base64,AAAA')).toBeUndefined();

    expect(sanitizeActionUrl('hugo://settings/profile?reauth=1')).toBe(
      'hugo://settings/profile?reauth=1',
    );
    expect(sanitizeActionUrl('https://hugo.localtest.me/approvals/1')).toBe(
      'https://hugo.localtest.me/approvals/1',
    );
    expect(sanitizeActionUrl('javascript:void(0)')).toBeUndefined();
  });

  it('presents rich browser notifications and fires sanitized deep-link on click', () => {
    const instances: Array<{
      title: string;
      options: unknown;
      onclick: ((this: unknown, ev: Event) => unknown) | null;
    }> = [];

    class FakeNotification {
      static permission: NotificationPermission = 'granted';
      onclick: ((this: unknown, ev: Event) => unknown) | null = null;
      constructor(title: string, options?: unknown) {
        instances.push({ title, options, onclick: null });
        const entry = instances[instances.length - 1];
        Object.defineProperty(this, 'onclick', {
          get: () => entry.onclick,
          set: (fn) => {
            entry.onclick = fn;
          },
        });
      }
    }

    const onNavigate = vi.fn();
    const res = presentBrowserNotification(sampleNotification, {
      notificationApi: FakeNotification as unknown as BrowserNotificationConstructor,
      onNavigate,
    });

    expect(res.presented).toBe(true);
    expect(res.actionUrl).toBe('hugo://settings/profile?reauth=1');
    expect(instances).toHaveLength(1);
    expect(instances[0].title).toBe(sampleNotification.title);
    expect(instances[0].options).toMatchObject({
      body: sampleNotification.body,
      icon: 'https://hugo.localtest.me/assets/icons/reauth.png',
      image: 'https://hugo.localtest.me/assets/cards/atlas.png',
      requireInteraction: true,
    });

    instances[0].onclick?.call(null, new Event('click'));
    expect(onNavigate).toHaveBeenCalledWith('hugo://settings/profile?reauth=1');
  });

  it('renders rich notification card, endpoints eligibility, and handles mark-read & action clicks', async () => {
    const user = userEvent.setup();
    const onMarkRead = vi.fn();
    const onOpenAction = vi.fn();

    render(
      <NotificationCenter
        state="ready"
        notifications={[sampleNotification]}
        endpoints={sampleEndpoints}
        onMarkRead={onMarkRead}
        onOpenAction={onOpenAction}
      />,
    );

    expect(screen.getByText('Companion re-authorization required')).toBeInTheDocument();
    expect(screen.getByText('Urgent')).toBeInTheDocument();
    expect(screen.getByText('1 companion skipped')).toBeInTheDocument();
    expect(screen.getByTestId(`notification-icon-${sampleNotification.id}`)).toHaveAttribute(
      'src',
      'https://hugo.localtest.me/assets/icons/reauth.png',
    );
    expect(screen.getByTestId(`notification-image-${sampleNotification.id}`)).toHaveAttribute(
      'src',
      'https://hugo.localtest.me/assets/cards/atlas.png',
    );

    // Companion endpoint explicitly displays excluded label.
    expect(screen.getByText('Excluded (companion)')).toBeInTheDocument();
    expect(screen.getByText('Eligible')).toBeInTheDocument();

    await user.click(screen.getByTestId(`notification-action-${sampleNotification.id}`));
    expect(onOpenAction).toHaveBeenCalledWith(
      'hugo://settings/profile?reauth=1',
      sampleNotification,
    );

    await user.click(screen.getByTestId(`notification-mark-read-${sampleNotification.id}`));
    expect(onMarkRead).toHaveBeenCalledWith(sampleNotification.id);
  });

  it('renders loading, empty, error (with retry), and offline states', async () => {
    const user = userEvent.setup();
    const onRetry = vi.fn();

    const { rerender } = render(
      <NotificationCenter state="loading" notifications={[]} />,
    );
    expect(screen.getByText('Loading')).toBeInTheDocument();

    rerender(<NotificationCenter state="empty" notifications={[]} />);
    expect(screen.getByText('No notifications yet')).toBeInTheDocument();

    rerender(
      <NotificationCenter
        state="error"
        notifications={[]}
        errorMessage="Backend unavailable"
        onRetry={onRetry}
      />,
    );
    expect(screen.getByText('Backend unavailable')).toBeInTheDocument();
    await user.click(screen.getByTestId('notifications-retry-btn'));
    expect(onRetry).toHaveBeenCalledTimes(1);

    rerender(<NotificationCenter state="offline" notifications={[]} />);
    expect(screen.getByText('Offline')).toBeInTheDocument();
  });
});

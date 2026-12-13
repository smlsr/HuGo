import { normalizeCloudBaseUrl } from './storage.ts';

export interface OriginPermissionManager {
  hasOriginPermission(cloudBaseUrl: string): Promise<boolean>;
  requestOriginPermission(cloudBaseUrl: string): Promise<boolean>;
}

export class OriginPermissionDeniedError extends Error {
  readonly originPattern: string;

  constructor(cloudBaseUrl: string) {
    const originPattern = toOriginPermissionPattern(cloudBaseUrl);
    super(
      `Host permission for ${originPattern} is required to connect to HuGo Cloud.`,
    );
    this.name = 'OriginPermissionDeniedError';
    this.originPattern = originPattern;
  }
}

export function toOriginPermissionPattern(cloudBaseUrl: string): string {
  return `${normalizeCloudBaseUrl(cloudBaseUrl)}/*`;
}

export class ChromeOriginPermissionManager implements OriginPermissionManager {
  async hasOriginPermission(cloudBaseUrl: string): Promise<boolean> {
    const originPattern = toOriginPermissionPattern(cloudBaseUrl);
    if (typeof chrome === 'undefined' || !chrome.permissions?.contains) {
      return true;
    }
    return chrome.permissions.contains({ origins: [originPattern] });
  }

  async requestOriginPermission(cloudBaseUrl: string): Promise<boolean> {
    const originPattern = toOriginPermissionPattern(cloudBaseUrl);
    if (typeof chrome === 'undefined' || !chrome.permissions) {
      return true;
    }
    if (!chrome.permissions.request) {
      return false;
    }
    // Invoke chrome.permissions.request directly on the synchronous user-gesture
    // turn without awaiting contains() first, which would drop transient user
    // activation in Chrome MV3. Chrome resolves true immediately if already granted.
    return chrome.permissions.request({ origins: [originPattern] });
  }
}

export class MemoryOriginPermissionManager implements OriginPermissionManager {
  private readonly granted = new Set<string>();
  private readonly allowRequests: boolean;
  readonly requestedOrigins: string[] = [];

  constructor(options?: {
    readonly initiallyGranted?: readonly string[];
    readonly allowRequests?: boolean;
  }) {
    this.allowRequests = options?.allowRequests ?? true;
    for (const raw of options?.initiallyGranted ?? []) {
      this.granted.add(toOriginPermissionPattern(raw));
    }
  }

  grant(cloudBaseUrl: string): void {
    this.granted.add(toOriginPermissionPattern(cloudBaseUrl));
  }

  revoke(cloudBaseUrl: string): void {
    this.granted.delete(toOriginPermissionPattern(cloudBaseUrl));
  }

  async hasOriginPermission(cloudBaseUrl: string): Promise<boolean> {
    return this.granted.has(toOriginPermissionPattern(cloudBaseUrl));
  }

  async requestOriginPermission(cloudBaseUrl: string): Promise<boolean> {
    const pattern = toOriginPermissionPattern(cloudBaseUrl);
    this.requestedOrigins.push(pattern);
    if (this.granted.has(pattern)) {
      return true;
    }
    if (!this.allowRequests) {
      return false;
    }
    this.granted.add(pattern);
    return true;
  }
}

export function createDefaultOriginPermissionManager(): OriginPermissionManager {
  return new ChromeOriginPermissionManager();
}

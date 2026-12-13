import { describe, expect, it, vi } from 'vitest';
import { installCryptoShim, sha256DigestShim } from '../cryptoShim';

function toHex(buf: ArrayBuffer): string {
  return Array.from(new Uint8Array(buf))
    .map((b) => b.toString(16).padStart(2, '0'))
    .join('');
}

describe('test cryptoShim (R2-14 & R2-15)', () => {
  const ABC_SHA256 = 'ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad';

  it('hashes both Uint8Array views and plain ArrayBuffers cleanly without instanceof ArrayBuffer checks', async () => {
    const bytes = new TextEncoder().encode('abc');
    const viewDigest = await sha256DigestShim.digest('SHA-256', bytes);
    const bufDigest = await sha256DigestShim.digest('SHA-256', bytes.buffer);
    expect(toHex(viewDigest)).toBe(ABC_SHA256);
    expect(toHex(bufDigest)).toBe(ABC_SHA256);
  });

  it('preserves existing Crypto methods such as getRandomValues when installing subtle', () => {
    const getRandomValues = vi.fn(<T extends ArrayBufferView>(arr: T) => arr);
    const fakeCrypto = { getRandomValues };
    const fakeGlobal = { crypto: fakeCrypto } as unknown as typeof globalThis;

    installCryptoShim(fakeGlobal);

    expect(fakeGlobal.crypto).toBe(fakeCrypto);
    expect(fakeGlobal.crypto.getRandomValues).toBe(getRandomValues);
    expect(fakeGlobal.crypto.subtle).toBe(sha256DigestShim);
  });
});

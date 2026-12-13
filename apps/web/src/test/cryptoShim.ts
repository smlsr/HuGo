import { createHash, webcrypto } from 'node:crypto';

function toBuffer(data: BufferSource): Buffer {
  if (ArrayBuffer.isView(data)) {
    return Buffer.from(data.buffer, data.byteOffset, data.byteLength);
  }
  return Buffer.from(new Uint8Array(data as ArrayBuffer));
}

export const sha256DigestShim = {
  async digest(algorithm: AlgorithmIdentifier, data: BufferSource): Promise<ArrayBuffer> {
    const name = typeof algorithm === 'string' ? algorithm : algorithm.name;
    if (name.toUpperCase() !== 'SHA-256') {
      throw new Error(`Unsupported digest algorithm in test setup: ${name}`);
    }
    const hash = createHash('sha256').update(toBuffer(data)).digest();
    return hash.buffer.slice(hash.byteOffset, hash.byteOffset + hash.byteLength) as ArrayBuffer;
  },
} as unknown as SubtleCrypto;

export function installCryptoShim(target: typeof globalThis = globalThis): void {
  if (typeof target.crypto === 'undefined') {
    Object.defineProperty(target, 'crypto', { configurable: true, value: webcrypto });
  } else if (!target.crypto.subtle) {
    Object.defineProperty(target.crypto, 'subtle', { configurable: true, value: sha256DigestShim });
  }
}

import '@testing-library/jest-dom/vitest';
import { createHash } from 'node:crypto';

if (typeof window !== 'undefined') {
  window.scrollTo = () => {};
}

// Deterministic SubtleCrypto SHA-256 digest in jsdom so uploadBlob works consistently in Vitest.
if (typeof globalThis.crypto === 'undefined' || !globalThis.crypto.subtle) {
  const existingCrypto = globalThis.crypto ?? ({} as Crypto);
  Object.defineProperty(globalThis, 'crypto', {
    configurable: true,
    value: {
      ...existingCrypto,
      subtle: {
        async digest(algorithm: AlgorithmIdentifier, data: BufferSource): Promise<ArrayBuffer> {
          const algoName = typeof algorithm === 'string' ? algorithm : algorithm.name;
          if (algoName.toUpperCase() !== 'SHA-256') {
            throw new Error(`Unsupported digest algorithm in test setup: ${algoName}`);
          }
          const view =
            data instanceof ArrayBuffer
              ? Buffer.from(data)
              : Buffer.from(data.buffer, data.byteOffset, data.byteLength);
          const hash = createHash('sha256').update(view).digest();
          return hash.buffer.slice(hash.byteOffset, hash.byteOffset + hash.byteLength);
        },
      },
    },
  });
}

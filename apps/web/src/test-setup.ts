import '@testing-library/jest-dom/vitest';
import { installCryptoShim } from './test/cryptoShim';

if (typeof window !== 'undefined') {
  window.scrollTo = () => {};
}

installCryptoShim();

import React from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { WebAppShell } from './app/router';

const renderMock = vi.fn();
const createRootMock = vi.fn(() => ({ render: renderMock }));

vi.mock('react-dom/client', () => ({
  default: { createRoot: createRootMock },
  createRoot: createRootMock,
}));

describe('CR-021: apps/web/src/main.tsx entrypoint', () => {
  afterEach(() => {
    renderMock.mockReset();
    createRootMock.mockClear();
    document.body.innerHTML = '';
    vi.resetModules();
  });

  it('AC1: mounts the full WebAppShell router inside StrictMode on #root', async () => {
    const rootEl = document.createElement('div');
    rootEl.id = 'root';
    document.body.appendChild(rootEl);

    await import('./main');

    expect(createRootMock).toHaveBeenCalledTimes(1);
    expect(createRootMock).toHaveBeenCalledWith(rootEl);
    expect(renderMock).toHaveBeenCalledTimes(1);

    const renderedElement = renderMock.mock.calls[0]?.[0] as React.ReactElement<{
      children?: React.ReactElement;
    }>;
    expect(renderedElement.type).toBe(React.StrictMode);
    expect(renderedElement.props.children?.type).toBe(WebAppShell);
  });
});

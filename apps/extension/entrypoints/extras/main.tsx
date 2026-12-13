import React from 'react';
import ReactDOM from 'react-dom/client';
import {
  ExtensionConnection,
  createDefaultExtensionStorage,
  createDefaultOriginPermissionManager,
} from '../../src/core/index.ts';
import { ExtensionApiClient } from '../../src/send/index.ts';
import { ExtensionExtrasPanel, PageRuleStore } from '../../src/extras/index.ts';

function ExtrasRoot() {
  const storage = React.useMemo(() => createDefaultExtensionStorage(), []);
  const permissions = React.useMemo(() => createDefaultOriginPermissionManager(), []);
  const connection = React.useMemo(
    () => new ExtensionConnection({ storage, permissions }),
    [storage, permissions],
  );
  const api = React.useMemo(() => new ExtensionApiClient({ storage, connection, permissions }), [storage, connection, permissions]);
  const ruleStore = React.useMemo(() => new PageRuleStore({ storage }), [storage]);
  const [tabInfo, setTabInfo] = React.useState<{ url: string; title: string }>({
    url: typeof window !== 'undefined' ? window.location.href : 'https://hugo.localtest.me',
    title: '',
  });
  const [botId, setBotId] = React.useState<string>('bot_atlas');

  React.useEffect(() => {
    void connection.listBots().then((res) => {
      const first = res.bots[0];
      if (first?.id) setBotId(first.id);
    }).catch(() => {});

    const chromeTabs = (
      globalThis as {
        chrome?: {
          tabs?: {
            query?: (
              q: { active: boolean; currentWindow: boolean },
              cb: (tabs: Array<{ url?: string; title?: string }>) => void,
            ) => void;
          };
        };
      }
    ).chrome?.tabs;
    chromeTabs?.query?.({ active: true, currentWindow: true }, (tabs) => {
      const active = tabs?.[0];
      if (active?.url) {
        setTabInfo({ url: active.url, title: active.title ?? '' });
      }
    });
  }, [connection]);

  return (
    <ExtensionExtrasPanel
      api={api}
      botId={botId}
      currentTabUrl={tabInfo.url}
      currentTabTitle={tabInfo.title}
      ruleStore={ruleStore}
    />
  );
}

const root = document.getElementById('root');
if (root) {
  ReactDOM.createRoot(root).render(
    <React.StrictMode>
      <ExtrasRoot />
    </React.StrictMode>,
  );
}

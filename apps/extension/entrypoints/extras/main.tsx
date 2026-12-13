import React from 'react';
import ReactDOM from 'react-dom/client';
import {
  ExtensionConnection,
  createDefaultExtensionStorage,
  createDefaultOriginPermissionManager,
} from '../../src/core/index.ts';
import { ExtensionApiClient } from '../../src/send/index.ts';
import { ExtensionExtrasPanel, PageRuleStore } from '../../src/extras/index.ts';

function isWebHttpUrl(url: string | undefined): url is string {
  if (!url) return false;
  try {
    const parsed = new URL(url);
    return parsed.protocol === 'http:' || parsed.protocol === 'https:';
  } catch {
    return false;
  }
}

function ExtrasRoot() {
  const storage = React.useMemo(() => createDefaultExtensionStorage(), []);
  const permissions = React.useMemo(() => createDefaultOriginPermissionManager(), []);
  const connection = React.useMemo(
    () => new ExtensionConnection({ storage, permissions }),
    [storage, permissions],
  );
  const api = React.useMemo(
    () => new ExtensionApiClient({ storage, connection, permissions }),
    [storage, connection, permissions],
  );
  const ruleStore = React.useMemo(() => new PageRuleStore({ storage }), [storage]);
  const [tabInfo, setTabInfo] = React.useState<{ url: string; title: string }>({
    url: '',
    title: '',
  });
  const [botId, setBotId] = React.useState<string>('');

  React.useEffect(() => {
    void connection
      .listBots()
      .then((res) => {
        const first = res.bots[0];
        if (first?.id) setBotId(first.id);
      })
      .catch(() => {});

    const chromeTabs = (
      globalThis as {
        chrome?: {
          tabs?: {
            query?: (
              q: { active?: boolean; lastFocusedWindow?: boolean; windowType?: 'normal' },
              cb: (tabs: Array<{ url?: string; title?: string }>) => void,
            ) => void;
          };
        };
      }
    ).chrome?.tabs;

    chromeTabs?.query?.(
      { active: true, lastFocusedWindow: true, windowType: 'normal' },
      (tabs) => {
        const candidate = tabs?.find((t) => isWebHttpUrl(t.url));
        if (candidate?.url) {
          setTabInfo({ url: candidate.url, title: candidate.title ?? '' });
          return;
        }
        chromeTabs.query?.({ active: true, windowType: 'normal' }, (allTabs) => {
          const webTab = allTabs?.find((t) => isWebHttpUrl(t.url));
          if (webTab?.url) {
            setTabInfo({ url: webTab.url, title: webTab.title ?? '' });
          }
        });
      },
    );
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

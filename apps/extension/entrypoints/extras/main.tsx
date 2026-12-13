import React from 'react';
import ReactDOM from 'react-dom/client';
import {
  ExtensionConnection,
  createDefaultExtensionStorage,
  createDefaultOriginPermissionManager,
} from '../../src/core/index.ts';
import { ExtensionApiClient } from '../../src/send/index.ts';
import {
  ExtensionExtrasPanel,
  PageRuleStore,
  resolveExtrasTargetTab,
  type ExtrasTabsApiLike,
} from '../../src/extras/index.ts';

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
  const [botState, setBotState] = React.useState<{
    loading: boolean;
    id: string;
    name: string;
  }>({ loading: true, id: '', name: '' });

  React.useEffect(() => {
    let cancelled = false;

    void connection
      .listBots()
      .then((res) => {
        if (cancelled) return;
        const first = res.kind === 'ok' ? res.bots[0] : undefined;
        const firstId = (first?.id ?? '').trim();
        if (firstId) {
          setBotState({
            loading: false,
            id: firstId,
            name: (first?.name ?? '').trim() || firstId,
          });
        } else {
          setBotState({ loading: false, id: '', name: '' });
        }
      })
      .catch(() => {
        if (!cancelled) {
          setBotState({ loading: false, id: '', name: '' });
        }
      });

    const chromeTabs = (
      globalThis as {
        chrome?: {
          tabs?: ExtrasTabsApiLike;
        };
      }
    ).chrome?.tabs;

    void resolveExtrasTargetTab({
      search: typeof window !== 'undefined' ? window.location.search : '',
      selfUrl: typeof window !== 'undefined' ? window.location.href : undefined,
      chromeTabs,
    }).then((resolved) => {
      if (!cancelled) {
        setTabInfo(resolved);
      }
    });

    return () => {
      cancelled = true;
    };
  }, [connection]);

  return (
    <ExtensionExtrasPanel
      api={api}
      botId={botState.id}
      botName={botState.name}
      botLoading={botState.loading}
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

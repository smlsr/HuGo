import { useCallback, useEffect, useRef, useState } from 'react';
import '@hugo/tokens/css';
import { EXTENSION_BUILD_INFO } from '../core/buildinfo.ts';
import { hasCapability, type ExtensionApiClient, type MyPermissions } from '../send/client.ts';
import { evaluateSiteBlocklist, sanitizeSourceUrl } from '../send/blocklist.ts';
import {
  ExtensionTeachClient,
  type TeachRecorderEvent,
  type TeachSession,
} from './teach.ts';
import {
  ExtensionMcpOAuthHelper,
  type CompleteMcpOAuthResult,
  type WebAuthFlowAdapter,
} from './oauth.ts';
import {
  PageRuleStore,
  watchThisPage,
  type PageRule,
  type Routine,
} from './rules.ts';
import type { ExtrasLogSink } from './logging.ts';

export type McpServerSummary = {
  id: string;
  name: string;
  status: 'connected' | 'signed_out';
};

export interface ExtensionExtrasPanelProps {
  api: ExtensionApiClient;
  botId: string;
  botName?: string;
  botLoading?: boolean;
  accountId?: string;
  currentTabUrl: string;
  currentTabTitle?: string;
  ruleStore: PageRuleStore;
  identity?: WebAuthFlowAdapter;
  mcpServers?: McpServerSummary[];
  /** Optional provider supplying recorded Teach events when stopping a session. */
  getRecordedEvents?: () => TeachRecorderEvent[];
  /** Optional callback triggered when starting/stopping local tab capture. */
  onRecordingStateChange?: (recording: boolean, protectedMode: boolean) => void;
  isOnline?: () => boolean;
  logger?: ExtrasLogSink;
}

type PanelState = 'loading' | 'offline' | 'error' | 'empty' | 'ready';

const defaultIsOnline = (): boolean =>
  typeof navigator === 'undefined' ? true : navigator.onLine !== false;

const defaultGetRecordedEvents = (): TeachRecorderEvent[] => [];

export function ExtensionExtrasPanel({
  api,
  botId,
  botName = '',
  botLoading = false,
  accountId = '',
  currentTabUrl,
  currentTabTitle = '',
  ruleStore,
  identity,
  mcpServers = [],
  getRecordedEvents = defaultGetRecordedEvents,
  onRecordingStateChange,
  isOnline = defaultIsOnline,
  logger,
}: ExtensionExtrasPanelProps) {
  const [panelState, setPanelState] = useState<PanelState>('loading');
  const [errorText, setErrorText] = useState<string>('');
  const [permissions, setPermissions] = useState<MyPermissions | null>(null);
  const [matchedRules, setMatchedRules] = useState<PageRule[]>([]);
  const [siteBlockedMessage, setSiteBlockedMessage] = useState<string | null>(null);

  // Teach state
  const [teachGoal, setTeachGoal] = useState<string>('');
  const [activeSession, setActiveSession] = useState<TeachSession | null>(null);
  const [protectedMode, setProtectedMode] = useState<boolean>(false);
  const [draftName, setDraftName] = useState<string>('');
  const [savedSkillName, setSavedSkillName] = useState<string | null>(null);
  const [teachFeedback, setTeachFeedback] = useState<string>('');
  const [teachBusy, setTeachBusy] = useState<boolean>(false);

  // OAuth state
  const [serverStatuses, setServerStatuses] = useState<Record<string, 'connected' | 'signed_out'>>(
    () =>
      Object.fromEntries(mcpServers.map((s) => [s.id, s.status])),
  );
  const [oauthBusyServerId, setOauthBusyServerId] = useState<string | null>(null);
  const [oauthFeedback, setOauthFeedback] = useState<string>('');

  // Rules & watch state
  const [watchBusy, setWatchBusy] = useState<boolean>(false);
  const [createdWatch, setCreatedWatch] = useState<Routine | null>(null);
  const [ruleFeedback, setRuleFeedback] = useState<string>('');
  const [runningRuleId, setRunningRuleId] = useState<string | null>(null);

  const isOnlineRef = useRef(isOnline);
  isOnlineRef.current = isOnline;
  const loggerRef = useRef(logger);
  loggerRef.current = logger;

  const teachClientRef = useRef<ExtensionTeachClient | null>(null);
  if (!teachClientRef.current) {
    teachClientRef.current = new ExtensionTeachClient({ api, logger: loggerRef.current });
  }

  const oauthHelperRef = useRef<ExtensionMcpOAuthHelper | null>(null);
  if (!oauthHelperRef.current) {
    oauthHelperRef.current = new ExtensionMcpOAuthHelper({
      api,
      identity,
      logger: loggerRef.current,
    });
  }

  const loadSeqRef = useRef(0);

  const loadPanel = useCallback(async () => {
    const seq = ++loadSeqRef.current;
    if (!isOnlineRef.current()) {
      setPanelState('offline');
      return;
    }
    setPanelState('loading');
    setErrorText('');
    try {
      const [permsOutcome, ruleMatch] = await Promise.all([
        api.getMyPermissions(),
        ruleStore.matchUrl(currentTabUrl, { botId, accountId }),
      ]);
      if (seq !== loadSeqRef.current) {
        return;
      }
      if (!permsOutcome.ok) {
        if (permsOutcome.kind === 'offline') {
          setPanelState('offline');
          return;
        }
        setErrorText(permsOutcome.message);
        setPanelState('error');
        return;
      }
      const perms = permsOutcome.data;
      setPermissions(perms);
      setMatchedRules(ruleMatch.matches);
      setSiteBlockedMessage(ruleMatch.blocked ? (ruleMatch.blockMessage ?? 'Blocked site.') : null);

      const hasAnyFeature =
        ruleMatch.matches.length > 0 ||
        mcpServers.length > 0 ||
        hasCapability(perms, 'teach', 'write') ||
        hasCapability(perms, 'routine', 'write');
      setPanelState(hasAnyFeature ? 'ready' : 'empty');
    } catch (err) {
      if (seq !== loadSeqRef.current) {
        return;
      }
      setErrorText(err instanceof Error ? err.message : 'Unable to load extension tools.');
      setPanelState('error');
    }
  }, [accountId, api, botId, currentTabUrl, mcpServers.length, ruleStore]);

  useEffect(() => {
    void loadPanel();
    return () => {
      loadSeqRef.current += 1;
    };
  }, [loadPanel]);

  const effectiveBotId = botId.trim();
  const hasBot = effectiveBotId.length > 0;
  const effectiveBotLabel =
    botName.trim() ||
    effectiveBotId ||
    (botLoading ? 'Loading…' : 'No bot selected');

  const canTeach = hasCapability(permissions, 'teach', 'write');
  const canMcpOAuth = hasCapability(permissions, 'mcp_server', 'write');
  const canWatch = hasCapability(permissions, 'routine', 'write');
  const canRunSkill = hasCapability(permissions, 'conversation', 'write');

  const blockCheck = evaluateSiteBlocklist(currentTabUrl);
  const safeTabUrl = sanitizeSourceUrl(currentTabUrl);

  const handleStartTeach = async () => {
    if (!hasBot || !canTeach || teachBusy || blockCheck.blocked) return;
    const goal = teachGoal.trim() || `Demonstrate task on ${currentTabTitle || safeTabUrl}`;
    setTeachBusy(true);
    setTeachFeedback('');
    try {
      const sess = await teachClientRef.current!.startSession({
        botId: effectiveBotId,
        goal,
        startUrl: currentTabUrl,
        accountId,
      });
      setActiveSession(sess);
      setSavedSkillName(null);
      onRecordingStateChange?.(true, protectedMode);
      setTeachFeedback('Recording demonstration. Status: recording.');
    } catch (err) {
      setTeachFeedback(err instanceof Error ? err.message : 'Failed to start Teach session.');
    } finally {
      setTeachBusy(false);
    }
  };

  const handleToggleProtected = () => {
    const next = !protectedMode;
    setProtectedMode(next);
    onRecordingStateChange?.(activeSession?.status === 'recording', next);
  };

  const handleStopTeach = async () => {
    if (!activeSession?.id || teachBusy) return;
    setTeachBusy(true);
    setTeachFeedback('');
    try {
      const events = getRecordedEvents();
      const stopped = await teachClientRef.current!.stopSession({
        sessionId: activeSession.id,
        events,
        reason: 'completed',
        compile: true,
        accountId,
        botId: effectiveBotId,
      });
      setActiveSession(stopped);
      if (stopped.draft?.name) {
        setDraftName(stopped.draft.name);
      }
      onRecordingStateChange?.(false, false);
      setTeachFeedback(
        `Draft ready: ${stopped.draft?.name ?? 'skill'} (${stopped.draft?.steps_count ?? events.length} steps).`,
      );
    } catch (err) {
      setTeachFeedback(err instanceof Error ? err.message : 'Failed to stop Teach session.');
    } finally {
      setTeachBusy(false);
    }
  };

  const handleSaveDraft = async () => {
    if (!hasBot || !activeSession?.id || teachBusy) return;
    const name = (draftName || activeSession.draft?.name || 'taught-skill').trim();
    setTeachBusy(true);
    setTeachFeedback('');
    try {
      const saved = await teachClientRef.current!.saveDraft({
        sessionId: activeSession.id,
        name,
        description: activeSession.draft?.description,
        skillMd: activeSession.draft?.skill_md,
        replayYaml: activeSession.draft?.replay_yaml,
        accountId,
        botId: effectiveBotId,
      });
      setActiveSession(saved);
      setSavedSkillName(name);
      setTeachFeedback(`Saved skill "${name}".`);
    } catch (err) {
      setTeachFeedback(err instanceof Error ? err.message : 'Failed to save draft skill.');
    } finally {
      setTeachBusy(false);
    }
  };

  const handleRunSavedSkill = async () => {
    if (!hasBot || !savedSkillName || !canRunSkill || teachBusy) return;
    setTeachBusy(true);
    setTeachFeedback('');
    try {
      await teachClientRef.current!.runSavedSkill({
        botId: effectiveBotId,
        skillName: savedSkillName,
        accountId,
      });
      setTeachFeedback(`Started skill "${savedSkillName}" on ${effectiveBotLabel}.`);
    } catch (err) {
      setTeachFeedback(err instanceof Error ? err.message : 'Failed to run saved skill.');
    } finally {
      setTeachBusy(false);
    }
  };

  const handleOAuthConnect = async (server: McpServerSummary) => {
    if (!canMcpOAuth || oauthBusyServerId) return;
    setOauthBusyServerId(server.id);
    setOauthFeedback('');
    try {
      const res: CompleteMcpOAuthResult = await oauthHelperRef.current!.completeMcpOAuth({
        serverId: server.id,
        accountId,
        botId: effectiveBotId,
      });
      setServerStatuses((prev) => ({
        ...prev,
        [server.id]: res.ok ? 'connected' : 'signed_out',
      }));
      setOauthFeedback(
        res.ok
          ? `Connected ${server.name}. Status: connected.`
          : res.message,
      );
    } finally {
      setOauthBusyServerId(null);
    }
  };

  const handleRunRuleSkill = async (rule: PageRule) => {
    const targetBotId = (rule.botId || effectiveBotId).trim();
    if (!hasBot || !targetBotId || !canRunSkill || runningRuleId) return;
    setRunningRuleId(rule.id);
    setRuleFeedback('');
    try {
      await teachClientRef.current!.runSavedSkill({
        botId: targetBotId,
        skillName: rule.skillName,
        prompt: `Apply on ${safeTabUrl}`,
        accountId,
      });
      setRuleFeedback(`Running skill "${rule.skillName}" for this page.`);
    } catch (err) {
      setRuleFeedback(err instanceof Error ? err.message : 'Could not run matching skill.');
    } finally {
      setRunningRuleId(null);
    }
  };

  const handleWatchPage = async () => {
    if (!hasBot || !canWatch || watchBusy) return;
    setWatchBusy(true);
    setRuleFeedback('');
    try {
      const result = await watchThisPage(
        api,
        {
          botId: effectiveBotId,
          url: currentTabUrl,
          title: currentTabTitle,
          accountId,
        },
        loggerRef.current,
      );
      if (result.ok) {
        setCreatedWatch(result.routine);
        setRuleFeedback(`Watching page via routine "${result.routine.name ?? 'Watch'}".`);
      } else {
        setRuleFeedback(result.message);
      }
    } finally {
      setWatchBusy(false);
    }
  };

  const footer = (
    <footer
      data-testid="ui-version"
      style={{
        marginTop: '12px',
        paddingTop: '8px',
        borderTop: '1px solid var(--hugo-border-subtle, #e2e8f0)',
        fontSize: '11px',
        color: 'var(--hugo-text-muted, #64748b)',
        display: 'flex',
        justifyContent: 'space-between',
      }}
    >
      <span>HuGo Extension Tools</span>
      <span>{EXTENSION_BUILD_INFO.version}</span>
    </footer>
  );

  if (panelState === 'loading' || botLoading) {
    return (
      <section data-testid="ext-extras-loading" style={{ padding: '12px' }}>
        <p>Loading Teach, OAuth, and Page Rules...</p>
        {footer}
      </section>
    );
  }

  if (panelState === 'offline') {
    return (
      <section data-testid="ext-extras-offline" style={{ padding: '12px' }}>
        <p>Status: Offline. Reconnect to use Teach, OAuth sign-in, or Page Rules.</p>
        <button
          type="button"
          data-testid="ext-extras-retry"
          onClick={() => void loadPanel()}
        >
          Retry
        </button>
        {footer}
      </section>
    );
  }

  if (panelState === 'error') {
    return (
      <section data-testid="ext-extras-error" style={{ padding: '12px' }}>
        <p role="alert">Status: Error — {errorText}</p>
        <button
          type="button"
          data-testid="ext-extras-retry"
          onClick={() => void loadPanel()}
        >
          Retry
        </button>
        {footer}
      </section>
    );
  }

  if (panelState === 'empty') {
    return (
      <section data-testid="ext-extras-empty" style={{ padding: '12px' }}>
        <p>Status: Empty — No page rules, MCP connectors, or teach permissions for this page.</p>
        {footer}
      </section>
    );
  }

  return (
    <section
      data-testid="ext-extras-ready"
      style={{
        padding: '12px',
        display: 'flex',
        flexDirection: 'column',
        gap: '12px',
        fontFamily: 'var(--hugo-font-sans, system-ui, sans-serif)',
      }}
    >
      <header>
        <h2 style={{ margin: 0, fontSize: '15px' }}>Teach, Connectors &amp; Page Rules</h2>
        <div style={{ fontSize: '12px', color: 'var(--hugo-text-muted, #64748b)' }}>
          Bot: {effectiveBotLabel} • Status: {hasBot ? 'Ready' : 'No bot selected'}
        </div>
      </header>

      {!hasBot && (
        <div
          role="status"
          data-testid="ext-extras-no-bot"
          style={{
            padding: '8px',
            borderRadius: '6px',
            background: '#fefce8',
            color: '#854d0e',
            fontSize: '12px',
          }}
        >
          Status: No bot available — connect to a workspace with at least one bot to use Teach, Watch, or skills.
        </div>
      )}

      {siteBlockedMessage && (
        <div
          role="alert"
          data-testid="ext-extras-blocked"
          style={{
            padding: '8px',
            borderRadius: '6px',
            background: '#fef2f2',
            color: '#991b1b',
            fontSize: '12px',
          }}
        >
          Status: Blocked — {siteBlockedMessage}
        </div>
      )}

      {/* Teach section */}
      {canTeach && (
        <div
          data-testid="ext-teach-section"
          style={{
            padding: '10px',
            border: '1px solid var(--hugo-border-subtle, #e2e8f0)',
            borderRadius: '8px',
            display: 'flex',
            flexDirection: 'column',
            gap: '8px',
          }}
        >
          <strong>Teach from this tab</strong>
          <input
            type="text"
            aria-label="Teach goal"
            data-testid="ext-teach-goal"
            placeholder="Describe what you are teaching..."
            value={teachGoal}
            onChange={(e) => setTeachGoal(e.target.value)}
            disabled={!hasBot || teachBusy || activeSession?.status === 'recording'}
          />
          <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap' }}>
            {activeSession?.status !== 'recording' ? (
              <button
                type="button"
                data-testid="ext-teach-start"
                disabled={!hasBot || teachBusy || blockCheck.blocked}
                onClick={() => void handleStartTeach()}
              >
                {teachBusy ? 'Starting...' : 'Start recording'}
              </button>
            ) : (
              <>
                <button
                  type="button"
                  data-testid="ext-teach-protected-toggle"
                  onClick={handleToggleProtected}
                >
                  {protectedMode ? 'Protected input: On' : 'Protected input: Off'}
                </button>
                <button
                  type="button"
                  data-testid="ext-teach-stop"
                  disabled={teachBusy}
                  onClick={() => void handleStopTeach()}
                >
                  {teachBusy ? 'Compiling...' : 'Stop & compile'}
                </button>
              </>
            )}
          </div>

          {activeSession?.status === 'drafted' && (
            <div data-testid="ext-teach-draft" style={{ display: 'flex', gap: '8px', alignItems: 'center' }}>
              <input
                type="text"
                aria-label="Draft skill name"
                data-testid="ext-teach-draft-name"
                value={draftName}
                onChange={(e) => setDraftName(e.target.value)}
                disabled={!hasBot || teachBusy}
              />
              <button
                type="button"
                data-testid="ext-teach-save"
                disabled={!hasBot || teachBusy}
                onClick={() => void handleSaveDraft()}
              >
                Save draft
              </button>
            </div>
          )}

          {savedSkillName && canRunSkill && (
            <button
              type="button"
              data-testid="ext-teach-run-skill"
              disabled={!hasBot || teachBusy}
              onClick={() => void handleRunSavedSkill()}
            >
              Run skill "{savedSkillName}"
            </button>
          )}

          {teachFeedback && (
            <div data-testid="ext-teach-status" style={{ fontSize: '12px' }}>
              {teachFeedback}
            </div>
          )}
        </div>
      )}

      {/* MCP OAuth sign-in helper */}
      {mcpServers.length > 0 && (
        <div
          data-testid="ext-oauth-section"
          style={{
            padding: '10px',
            border: '1px solid var(--hugo-border-subtle, #e2e8f0)',
            borderRadius: '8px',
            display: 'flex',
            flexDirection: 'column',
            gap: '8px',
          }}
        >
          <strong>MCP Connector Sign-In</strong>
          {mcpServers.map((server) => {
            const st = serverStatuses[server.id] ?? server.status;
            return (
              <div
                key={server.id}
                data-testid={`ext-oauth-server-${server.id}`}
                style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '8px' }}
              >
                <span>
                  {server.name} — <span>{st === 'connected' ? 'Connected' : 'Signed out'}</span>
                </span>
                {canMcpOAuth && (
                  <button
                    type="button"
                    data-testid={`ext-oauth-connect-${server.id}`}
                    disabled={oauthBusyServerId !== null}
                    onClick={() => void handleOAuthConnect(server)}
                  >
                    {oauthBusyServerId === server.id
                      ? 'Signing in...'
                      : st === 'connected'
                        ? 'Reconnect'
                        : 'Sign in'}
                  </button>
                )}
              </div>
            );
          })}
          {oauthFeedback && (
            <div data-testid="ext-oauth-status" style={{ fontSize: '12px' }}>
              {oauthFeedback}
            </div>
          )}
        </div>
      )}

      {/* Page Rules & Watch This Page */}
      <div
        data-testid="ext-rules-section"
        style={{
          padding: '10px',
          border: '1px solid var(--hugo-border-subtle, #e2e8f0)',
          borderRadius: '8px',
          display: 'flex',
          flexDirection: 'column',
          gap: '8px',
        }}
      >
        <strong>Page Rules &amp; Watch</strong>
        {matchedRules.length === 0 ? (
          <div data-testid="ext-rules-none" style={{ fontSize: '12px' }}>
            No page rules match this URL.
          </div>
        ) : (
          matchedRules.map((rule) => (
            <div
              key={rule.id}
              data-testid={`ext-rule-offer-${rule.id}`}
              style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '8px' }}
            >
              <span>
                {rule.name} ({rule.skillName})
              </span>
              {canRunSkill && (
                <button
                  type="button"
                  data-testid={`ext-rule-run-${rule.id}`}
                  disabled={!hasBot || runningRuleId !== null}
                  onClick={() => void handleRunRuleSkill(rule)}
                >
                  {runningRuleId === rule.id ? 'Running...' : 'Offer skill'}
                </button>
              )}
            </div>
          ))
        )}

        {canWatch && (
          <button
            type="button"
            data-testid="ext-watch-page"
            disabled={!hasBot || watchBusy || blockCheck.blocked}
            onClick={() => void handleWatchPage()}
          >
            {watchBusy ? 'Creating watch...' : 'Watch this page'}
          </button>
        )}

        {createdWatch && (
          <div data-testid="ext-watch-created" style={{ fontSize: '12px' }}>
            Status: Active — Routine {createdWatch.name}
          </div>
        )}

        {ruleFeedback && (
          <div data-testid="ext-rules-status" style={{ fontSize: '12px' }}>
            {ruleFeedback}
          </div>
        )}
      </div>

      {footer}
    </section>
  );
}

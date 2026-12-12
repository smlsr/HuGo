import { createRef } from 'react';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, test, vi } from 'vitest';
import { Composer, MessageList, type ChatTimelineEntry } from '../chat';
import {
  ComputerScreenCanvas,
  LiveTerminal,
  type ComputerInputEvent,
  type LiveTerminalHandle,
} from '../live';
import {
  DialogContent,
  DialogRoot,
  DialogTrigger,
  RosterRow,
  ScreenState,
  Switch,
  TabsList,
  TabsPanel,
  TabsRoot,
  TabsTab,
} from '../ui';

describe('UIF-WEB-UI shared UI, chat timeline, and live computer components', () => {
  test('UIF-WEB-UI AC3: message list, activity row, composer, live screen, terminal, and Base UI primitives work with SCREENS.md test ids', async () => {
    const user = userEvent.setup();

    // 1. MessageList + ActivityRow expand + conv-new
    const onNewConv = vi.fn();
    const entries: ChatTimelineEntry[] = [
      {
        id: 'e1',
        message: {
          id: 'm1',
          role: 'assistant',
          blocks: [{ kind: 'text', text: 'Checking CRM export…' }],
        },
        streaming: true,
        activities: [
          {
            state: 'finished',
            data: {
              call_id: 'call_1',
              tool: 'browser_click',
              kind: 'change',
              summary: 'Click Export CSV',
              decision: 'allow',
              outcome: 'ok',
              duration_ms: 145,
            },
          },
        ],
      },
    ];
    {
      const { unmount } = render(
        <MessageList entries={entries} botName="Atlas" onNewConversation={onNewConv} />,
      );
      expect(screen.getByText('Checking CRM export…')).toBeInTheDocument();
      expect(screen.getByText('Streaming')).toBeInTheDocument();
      await user.click(screen.getByTestId('conv-new'));
      expect(onNewConv).toHaveBeenCalledTimes(1);

      const activityRow = screen.getByTestId('activity-row');
      await user.click(activityRow);
      expect(screen.getByTestId('activity-row-detail')).toHaveTextContent('Duration: 145 ms');
      unmount();
    }

    // 2. Composer send, attach, and cancel run
    {
      const onSend = vi.fn().mockResolvedValue(undefined);
      const onCancel = vi.fn();
      const onAttach = vi.fn();
      const { unmount } = render(
        <Composer
          onSend={onSend}
          onCancelRun={onCancel}
          onAttachFiles={onAttach}
          running
        />,
      );

      const file = new File(['hello'], 'notes.txt', { type: 'text/plain' });
      await user.upload(screen.getByTestId('attach-file-input'), file);
      expect(onAttach).toHaveBeenCalledTimes(1);
      expect(screen.getByTestId('composer-attachments')).toHaveTextContent('notes.txt');

      await user.type(screen.getByTestId('composer-input'), 'Summarize notes');
      await user.click(screen.getByTestId('composer-send'));
      expect(onSend).toHaveBeenCalledTimes(1);
      expect(onSend).toHaveBeenCalledWith('Summarize notes', [file]);

      await user.click(screen.getByTestId('run-cancel'));
      expect(onCancel).toHaveBeenCalledTimes(1);
      unmount();
    }

    // 3. ComputerScreenCanvas: fenced input + takeover/handback/restart + 403 error
    {
      const events: ComputerInputEvent[] = [];
      const onTakeOver = vi.fn().mockResolvedValueOnce({
        response: { status: 403 },
        error: { detail: 'Takeover forbidden.' },
      });
      const onHandBack = vi.fn().mockResolvedValue(undefined);
      const onRestart = vi.fn().mockResolvedValue(undefined);

      const { rerender, unmount } = render(
        <ComputerScreenCanvas
          computerName="atlas-box"
          streamState="live"
          takenOver={false}
          onInput={(ev) => events.push(ev)}
          onTakeOver={onTakeOver}
          onHandBack={onHandBack}
          onRestartBrowser={onRestart}
        />,
      );

      // Input ignored while bot is driving
      const canvas = screen.getByTestId('computer-screen-canvas');
      fireEvent.pointerDown(canvas, { clientX: 100, clientY: 50, button: 0 });
      fireEvent.keyDown(canvas, { key: 'Enter', code: 'Enter' });
      expect(events).toHaveLength(0);

      // 403 on takeover shows error and re-enables
      await user.click(screen.getByTestId('screen-takeover'));
      await waitFor(() => {
        expect(screen.getByTestId('live-error')).toHaveTextContent('Takeover forbidden.');
      });
      expect(screen.getByTestId('screen-takeover')).not.toBeDisabled();

      // Switch to takenOver=true -> input forwards + handback & restart fire
      rerender(
        <ComputerScreenCanvas
          computerName="atlas-box"
          streamState="live"
          takenOver
          onInput={(ev) => events.push(ev)}
          onTakeOver={onTakeOver}
          onHandBack={onHandBack}
          onRestartBrowser={onRestart}
        />,
      );
      fireEvent.pointerDown(canvas, { clientX: 100, clientY: 50, button: 0 });
      fireEvent.keyDown(canvas, { key: 'a', code: 'KeyA' });
      expect(events.map((e) => e.kind)).toEqual(['pointerdown', 'keydown']);

      await user.click(screen.getByTestId('screen-handback'));
      expect(onHandBack).toHaveBeenCalledTimes(1);
      await user.click(screen.getByTestId('browser-restart'));
      expect(onRestart).toHaveBeenCalledTimes(1);
      unmount();
    }

    // 4. LiveTerminal: streams command input and renders written output
    {
      const termRef = createRef<LiveTerminalHandle>();
      const onInput = vi.fn();
      const { unmount } = render(
        <LiveTerminal
          ref={termRef}
          title="atlas-box shell"
          connectionState="connected"
          onInput={onInput}
        />,
      );

      await user.type(screen.getByTestId('term-input'), 'ls -la{Enter}');
      expect(onInput).toHaveBeenCalledWith('ls -la\n');

      act(() => {
        termRef.current?.write('README.md\n');
      });
      expect(screen.getByTestId('term-output')).toHaveTextContent('README.md');
      unmount();
    }

    // 5. RosterRow + ScreenState (5 states) + Base UI Dialog, Tabs, Switch
    {
      const onSelect = vi.fn();
      const onRetry = vi.fn();
      const onToggle = vi.fn();
      const { unmount } = render(
        <div>
          <RosterRow
            id="bot_atlas"
            name="Atlas"
            identity="teal"
            statusTone="ok"
            statusLabel="Working"
            activitySummary="Reading CRM export"
            deviceLabel="mac-studio"
            unreadCount={3}
            onSelect={onSelect}
          />
          <ScreenState state="loading" />
          <ScreenState state="empty" emptyTitle="No bots yet" />
          <ScreenState
            state="error"
            errorMessage="API unavailable"
            onRetry={onRetry}
            retryTestId="login-error-retry"
          />
          <ScreenState state="offline" />
          <ScreenState state="ready">
            <span>Ready content</span>
          </ScreenState>
          <Switch label="Auto-approve reads" onCheckedChange={onToggle} />
          <TabsRoot defaultValue="general">
            <TabsList>
              <TabsTab value="general" data-testid="panel-tab">
                General
              </TabsTab>
              <TabsTab value="tools">Tools</TabsTab>
            </TabsList>
            <TabsPanel value="general">General panel</TabsPanel>
            <TabsPanel value="tools">Tools panel</TabsPanel>
          </TabsRoot>
          <DialogRoot>
            <DialogTrigger data-testid="open-dialog">Open dialog</DialogTrigger>
            <DialogContent title="Confirm action">Dialog body</DialogContent>
          </DialogRoot>
        </div>,
      );

      await user.click(screen.getByTestId('roster-row'));
      expect(onSelect).toHaveBeenCalledWith('bot_atlas');
      await user.click(screen.getByTestId('login-error-retry'));
      expect(onRetry).toHaveBeenCalledTimes(1);
      expect(screen.getByText('Ready content')).toBeInTheDocument();

      await user.click(screen.getByRole('switch'));
      expect(onToggle).toHaveBeenCalledTimes(1);

      await user.click(screen.getByText('Tools'));
      expect(screen.getByText('Tools panel')).toBeVisible();

      await user.click(screen.getByTestId('open-dialog'));
      expect(screen.getByText('Confirm action')).toBeInTheDocument();
      unmount();
    }
  });
});

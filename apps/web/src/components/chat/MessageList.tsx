import type { ReactNode } from 'react';
import type { EventMessageBlock, MessageCreatedData } from '@hugo/api-client-ts';
import { Button, StatusPill } from '../ui';
import { ActivityRow, type ActivityItem } from './ActivityRow';

export interface ChatTimelineEntry {
  id: string;
  message?: MessageCreatedData;
  activities?: ActivityItem[];
  card?: ReactNode;
  streaming?: boolean;
}

export interface MessageListProps {
  entries: ChatTimelineEntry[];
  botName?: string;
  onNewConversation?: () => void;
}

function renderBlock(block: EventMessageBlock, index: number): ReactNode {
  switch (block.kind) {
    case 'text':
      return (
        <p key={index} className="m-0 whitespace-pre-wrap">
          {block.text ?? ''}
        </p>
      );
    case 'thinking':
      return (
        <p
          key={index}
          className="m-0 italic"
          style={{
            color: 'var(--hugo-ink-muted)',
            fontSize: 'var(--hugo-type-caption-size)',
          }}
        >
          {block.text ?? 'Thinking…'}
        </p>
      );
    case 'image':
      return (
        <div
          key={index}
          className="border px-2.5 py-1.5 font-mono"
          style={{
            borderColor: 'var(--hugo-fill-border)',
            borderRadius: 'var(--hugo-radius-sm)',
            fontSize: 'var(--hugo-type-caption-size)',
            color: 'var(--hugo-ink-secondary)',
          }}
        >
          Image attachment: {block.ref ?? block.mime_type ?? 'image'}
        </div>
      );
    case 'tool_call':
    case 'tool_result':
      return (
        <div
          key={index}
          className="font-mono"
          style={{
            color: 'var(--hugo-ink-code)',
            fontSize: 'var(--hugo-type-caption-size)',
          }}
        >
          [{block.kind}] {block.ref ?? block.text ?? ''}
        </div>
      );
    default: {
      const _exhaustive: never = block.kind;
      return _exhaustive;
    }
  }
}

export function MessageList({ entries, botName = 'Bot', onNewConversation }: MessageListProps) {
  if (entries.length === 0) {
    return (
      <div
        data-testid="message-list-empty"
        className="flex flex-col items-start gap-3 border p-6"
        style={{
          backgroundColor: 'var(--hugo-surface-card)',
          borderColor: 'var(--hugo-fill-border)',
          borderRadius: 'var(--hugo-radius-lg)',
        }}
      >
        <StatusPill tone="idle" label="No messages yet" />
        <p className="m-0" style={{ color: 'var(--hugo-ink-secondary)' }}>
          Start a conversation with {botName}.
        </p>
        {onNewConversation !== undefined && (
          <Button data-testid="conv-new" onClick={onNewConversation}>
            New conversation
          </Button>
        )}
      </div>
    );
  }

  return (
    <div data-testid="message-list" className="space-y-3" role="log" aria-live="polite">
      {onNewConversation !== undefined && (
        <div className="flex justify-end">
          <Button data-testid="conv-new" size="sm" variant="ghost" onClick={onNewConversation}>
            New conversation
          </Button>
        </div>
      )}

      {entries.map((entry) => {
        const isUser = entry.message?.role === 'user';
        return (
          <div key={entry.id} className="space-y-2">
            {entry.message !== undefined && (
              <article
                data-testid="message-bubble"
                data-role={entry.message.role}
                className="border p-3.5 space-y-2"
                style={{
                  backgroundColor: isUser
                    ? 'var(--hugo-fill-control)'
                    : 'var(--hugo-surface-card)',
                  borderColor: 'var(--hugo-fill-border)',
                  borderRadius: 'var(--hugo-radius-lg)',
                  color: 'var(--hugo-ink-primary)',
                }}
              >
                <div className="flex items-center justify-between gap-2">
                  <span
                    className="font-medium"
                    style={{
                      color: 'var(--hugo-ink-secondary)',
                      fontSize: 'var(--hugo-type-caption-size)',
                    }}
                  >
                    {isUser ? 'You' : entry.message.role === 'assistant' ? botName : entry.message.role}
                  </span>
                  {entry.streaming === true && <StatusPill tone="info" label="Streaming" />}
                </div>
                <div className="space-y-1.5">
                  {entry.message.blocks.map((block, idx) => renderBlock(block, idx))}
                </div>
              </article>
            )}

            {entry.activities !== undefined && entry.activities.length > 0 && (
              <div className="space-y-1.5 pl-2">
                {entry.activities.map((activity) => (
                  <ActivityRow key={activity.data.call_id} activity={activity} />
                ))}
              </div>
            )}

            {entry.card !== undefined && <div>{entry.card}</div>}
          </div>
        );
      })}
    </div>
  );
}

import { useRef, useState } from 'react';
import { Button } from '../ui';

export interface ComposerProps {
  onSend: (text: string, files: File[]) => void | Promise<void>;
  onCancelRun?: () => void | Promise<void>;
  onAttachFiles?: (files: File[]) => void | Promise<void>;
  running?: boolean;
  disabled?: boolean;
  placeholder?: string;
}

export function Composer({
  onSend,
  onCancelRun,
  onAttachFiles,
  running = false,
  disabled = false,
  placeholder = 'Message bot…',
}: ComposerProps) {
  const [text, setText] = useState('');
  const [files, setFiles] = useState<File[]>([]);
  const [sending, setSending] = useState(false);
  const fileInputRef = useRef<HTMLInputElement | null>(null);

  const canSend = !disabled && !sending && (text.trim() !== '' || files.length > 0);

  const handleSend = async () => {
    if (!canSend) return;
    const payloadText = text.trim();
    const payloadFiles = [...files];
    setSending(true);
    try {
      await onSend(payloadText, payloadFiles);
      setText('');
      setFiles([]);
    } finally {
      setSending(false);
    }
  };

  const handleFileChange = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const selected = Array.from(e.target.files ?? []);
    if (selected.length === 0) return;
    setFiles((prev) => [...prev, ...selected]);
    if (onAttachFiles !== undefined) {
      await onAttachFiles(selected);
    }
    e.target.value = '';
  };

  return (
    <div
      data-testid="composer"
      className="border p-3 space-y-2"
      style={{
        backgroundColor: 'var(--hugo-surface-card)',
        borderColor: 'var(--hugo-fill-border-strong)',
        borderRadius: 'var(--hugo-radius-lg)',
      }}
    >
      {files.length > 0 && (
        <div data-testid="composer-attachments" className="flex flex-wrap gap-1.5">
          {files.map((file, idx) => (
            <span
              key={`${file.name}-${idx}`}
              className="inline-flex items-center gap-1.5 border px-2 py-0.5 font-mono"
              style={{
                backgroundColor: 'var(--hugo-fill-muted)',
                borderColor: 'var(--hugo-fill-border)',
                borderRadius: 'var(--hugo-radius-sm)',
                fontSize: 'var(--hugo-type-caption-size)',
              }}
            >
              {file.name}
            </span>
          ))}
        </div>
      )}

      <textarea
        data-testid="composer-input"
        rows={2}
        value={text}
        disabled={disabled || sending}
        placeholder={placeholder}
        onChange={(e) => setText(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === 'Enter' && !e.shiftKey) {
            e.preventDefault();
            void handleSend();
          }
        }}
        className="hugo-focus-ring w-full resize-y border p-2.5"
        style={{
          backgroundColor: 'var(--hugo-fill-subtle)',
          borderColor: 'var(--hugo-fill-border)',
          borderRadius: 'var(--hugo-radius-md)',
          color: 'var(--hugo-ink-primary)',
          fontFamily: 'var(--hugo-type-font-sans)',
          fontSize: 'var(--hugo-type-body-size)',
          maxHeight: 'var(--hugo-control-composer-max-height)',
        }}
      />

      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <input
            ref={fileInputRef}
            data-testid="attach-file-input"
            type="file"
            multiple
            className="hidden"
            onChange={(e) => {
              void handleFileChange(e);
            }}
          />
          <Button
            data-testid="attach-file"
            variant="ghost"
            size="sm"
            disabled={disabled || sending}
            onClick={() => fileInputRef.current?.click()}
          >
            Attach file
          </Button>
        </div>

        <div className="flex items-center gap-2">
          {running && onCancelRun !== undefined && (
            <Button
              data-testid="run-cancel"
              variant="danger"
              size="sm"
              onClick={() => {
                void onCancelRun();
              }}
            >
              Stop run
            </Button>
          )}
          <Button
            data-testid="composer-send"
            variant="primary"
            size="sm"
            disabled={!canSend}
            onClick={() => {
              void handleSend();
            }}
          >
            {sending ? 'Sending…' : 'Send'}
          </Button>
        </div>
      </div>
    </div>
  );
}

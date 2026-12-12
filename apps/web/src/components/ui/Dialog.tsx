import { Dialog as BaseDialog } from '@base-ui/react/dialog';
import { mergeBaseClassName } from './cn';

export const DialogRoot = BaseDialog.Root;
export const DialogTrigger = BaseDialog.Trigger;
export const DialogClose = BaseDialog.Close;

export interface DialogContentProps
  extends React.ComponentPropsWithoutRef<typeof BaseDialog.Popup> {
  title: string;
  description?: string;
}

export function DialogContent({
  title,
  description,
  className,
  style,
  children,
  ...props
}: DialogContentProps) {
  return (
    <BaseDialog.Portal>
      <BaseDialog.Backdrop
        className="fixed inset-0 z-40"
        style={{ backgroundColor: 'var(--hugo-surface-overlay)' }}
      />
      <BaseDialog.Popup
        className={mergeBaseClassName(
          'fixed left-1/2 top-1/2 z-50 w-full max-w-lg -translate-x-1/2 -translate-y-1/2 border p-6 shadow-xl',
          className,
        )}
        style={{
          backgroundColor: 'var(--hugo-surface-elevated)',
          borderColor: 'var(--hugo-fill-border-strong)',
          borderRadius: 'var(--hugo-radius-xl)',
          color: 'var(--hugo-ink-primary)',
          ...style,
        }}
        {...props}
      >
        <BaseDialog.Title
          className="m-0 mb-2"
          style={{
            fontSize: 'var(--hugo-type-heading-size)',
            lineHeight: 'var(--hugo-type-heading-line-height)',
            fontWeight: 'var(--hugo-type-heading-weight)',
          }}
        >
          {title}
        </BaseDialog.Title>
        {description !== undefined && (
          <BaseDialog.Description
            className="m-0 mb-4"
            style={{
              fontSize: 'var(--hugo-type-body-size)',
              color: 'var(--hugo-ink-secondary)',
            }}
          >
            {description}
          </BaseDialog.Description>
        )}
        {children}
      </BaseDialog.Popup>
    </BaseDialog.Portal>
  );
}

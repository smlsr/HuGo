import { Switch as BaseSwitch } from '@base-ui/react/switch';
import { mergeBaseClassName } from './cn';

export interface SwitchProps extends React.ComponentPropsWithoutRef<typeof BaseSwitch.Root> {
  label?: string;
}

export function Switch({ label, className, style, ...props }: SwitchProps) {
  return (
    <label className="inline-flex items-center gap-2 cursor-pointer">
      <BaseSwitch.Root
        className={mergeBaseClassName(
          'hugo-focus-ring hugo-transition relative inline-flex h-6 w-11 items-center border p-0.5 disabled:opacity-50 disabled:cursor-not-allowed',
          className,
        )}
        style={{
          borderRadius: 'var(--hugo-radius-pill)',
          backgroundColor: 'var(--hugo-fill-control)',
          borderColor: 'var(--hugo-fill-border-strong)',
          ...style,
        }}
        {...props}
      >
        <BaseSwitch.Thumb
          className="hugo-transition block h-4 w-4 data-[checked]:translate-x-5"
          style={{
            borderRadius: 'var(--hugo-radius-pill)',
            backgroundColor: 'var(--hugo-ink-primary)',
          }}
        />
      </BaseSwitch.Root>
      {label !== undefined && (
        <span style={{ color: 'var(--hugo-ink-primary)', fontSize: 'var(--hugo-type-body-size)' }}>
          {label}
        </span>
      )}
    </label>
  );
}

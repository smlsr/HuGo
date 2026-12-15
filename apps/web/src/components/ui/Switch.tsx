import type { CSSProperties } from 'react';
import { Switch as BaseSwitch } from '@base-ui/react/switch';
import { cn } from './cn';

export interface SwitchProps extends React.ComponentPropsWithoutRef<typeof BaseSwitch.Root> {
  label?: string;
}

export function Switch({
  label,
  className,
  style,
  disabled,
  render,
  ...props
}: SwitchProps) {
  const resolveClassName = (state: BaseSwitch.Root.State): string => {
    const base = cn(
      'hugo-focus-ring hugo-transition hugo-switch-track relative inline-flex h-6 w-11 shrink-0 items-center border p-0.5 disabled:opacity-50 disabled:cursor-not-allowed data-[disabled]:opacity-50 data-[disabled]:cursor-not-allowed',
      state.checked
        ? 'hugo-switch-track--checked bg-[#2563eb] border-[#3b82f6]'
        : 'hugo-switch-track--unchecked',
    );
    if (typeof className === 'function') {
      return cn(base, className(state));
    }
    return cn(base, className);
  };

  const resolveStyle = (state: BaseSwitch.Root.State): CSSProperties => {
    const callerStyle = typeof style === 'function' ? style(state) : style;
    return {
      borderRadius: 'var(--hugo-radius-pill)',
      backgroundColor: state.checked
        ? 'var(--hugo-switch-track-on, #2563EB)'
        : 'var(--hugo-switch-track-off, var(--hugo-fill-control))',
      borderColor: state.checked
        ? 'var(--hugo-switch-border-on, #3B82F6)'
        : 'var(--hugo-switch-border-off, var(--hugo-fill-border-strong))',
      boxShadow: state.checked ? 'var(--hugo-switch-glow-on)' : 'none',
      ...callerStyle,
    };
  };

  return (
    <label
      className={cn(
        'inline-flex items-center gap-2',
        disabled ? 'cursor-not-allowed opacity-70' : 'cursor-pointer',
      )}
    >
      <BaseSwitch.Root
        disabled={disabled}
        className={resolveClassName}
        style={resolveStyle}
        render={
          render ??
          ((renderProps, state) => (
            <span {...renderProps} data-state={state.checked ? 'checked' : 'unchecked'} />
          ))
        }
        {...props}
      >
        <BaseSwitch.Thumb
          className={(state) =>
            cn(
              'hugo-transition hugo-switch-thumb block h-4 w-4 data-[checked]:translate-x-5',
              state.checked ? 'translate-x-5' : 'translate-x-0',
            )
          }
          style={(state) => ({
            borderRadius: 'var(--hugo-radius-pill)',
            backgroundColor: state.checked
              ? 'var(--hugo-switch-thumb-on, #FFFFFF)'
              : 'var(--hugo-switch-thumb-off, var(--hugo-ink-primary))',
          })}
          render={(renderProps, state) => (
            <span {...renderProps} data-state={state.checked ? 'checked' : 'unchecked'} />
          )}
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

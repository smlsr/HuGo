import type { CSSProperties } from 'react';
import { Button as BaseButton } from '@base-ui/react/button';
import { mergeBaseClassName } from './cn';

export type ButtonVariant = 'default' | 'primary' | 'danger' | 'ghost' | 'outline';
export type ButtonSize = 'sm' | 'md' | 'lg';

export interface ButtonProps extends React.ComponentPropsWithoutRef<typeof BaseButton> {
  variant?: ButtonVariant;
  size?: ButtonSize;
}

function getVariantStyle(variant: ButtonVariant): CSSProperties {
  switch (variant) {
    case 'default':
      return {
        backgroundColor: 'var(--hugo-fill-control)',
        color: 'var(--hugo-ink-primary)',
        borderColor: 'var(--hugo-fill-border-strong)',
      };
    case 'primary':
      return {
        backgroundColor: 'var(--hugo-bot-accent, var(--hugo-identity-indigo))',
        color: 'var(--hugo-ink-inverse)',
        borderColor: 'var(--hugo-bot-accent, var(--hugo-identity-indigo))',
      };
    case 'danger':
      return {
        backgroundColor: 'var(--hugo-status-error-surface)',
        color: 'var(--hugo-status-error)',
        borderColor: 'var(--hugo-status-error)',
      };
    case 'ghost':
      return {
        backgroundColor: 'transparent',
        color: 'var(--hugo-ink-secondary)',
        borderColor: 'transparent',
      };
    case 'outline':
      return {
        backgroundColor: 'transparent',
        color: 'var(--hugo-ink-primary)',
        borderColor: 'var(--hugo-fill-border-strong)',
      };
    default: {
      const _exhaustive: never = variant;
      return _exhaustive;
    }
  }
}

function getSizeStyle(size: ButtonSize): CSSProperties {
  switch (size) {
    case 'sm':
      return {
        minHeight: 'var(--hugo-control-height-sm, 28px)',
        paddingLeft: 'var(--hugo-control-padding-x-sm, 14px)',
        paddingRight: 'var(--hugo-control-padding-x-sm, 14px)',
        paddingTop: '6px',
        paddingBottom: '6px',
        fontSize: 'var(--hugo-type-caption-size)',
        whiteSpace: 'nowrap',
        boxSizing: 'border-box',
      };
    case 'md':
      return {
        minHeight: 'var(--hugo-control-height-md, 36px)',
        paddingLeft: 'var(--hugo-control-padding-x-md, 16px)',
        paddingRight: 'var(--hugo-control-padding-x-md, 16px)',
        paddingTop: '8px',
        paddingBottom: '8px',
        fontSize: 'var(--hugo-type-body-size)',
        whiteSpace: 'nowrap',
        boxSizing: 'border-box',
      };
    case 'lg':
      return {
        minHeight: 'var(--hugo-control-height-lg, 44px)',
        paddingLeft: 'var(--hugo-control-padding-x-lg, 20px)',
        paddingRight: 'var(--hugo-control-padding-x-lg, 20px)',
        paddingTop: '10px',
        paddingBottom: '10px',
        fontSize: 'var(--hugo-type-body-size)',
        whiteSpace: 'nowrap',
        boxSizing: 'border-box',
      };
    default: {
      const _exhaustive: never = size;
      return _exhaustive;
    }
  }
}

export function Button({
  variant = 'default',
  size = 'md',
  className,
  style,
  type = 'button',
  ...props
}: ButtonProps) {
  return (
    <BaseButton
      type={type}
      className={mergeBaseClassName(
        'hugo-focus-ring hugo-transition inline-flex items-center justify-center gap-2 border font-medium cursor-pointer disabled:opacity-50 disabled:cursor-not-allowed',
        className,
      )}
      style={{
        borderRadius: 'var(--hugo-radius-md)',
        ...getVariantStyle(variant),
        ...getSizeStyle(size),
        ...style,
      }}
      {...props}
    />
  );
}

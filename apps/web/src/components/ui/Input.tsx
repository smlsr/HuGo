import { Input as BaseInput } from '@base-ui/react/input';
import { mergeBaseClassName } from './cn';

export type InputProps = React.ComponentPropsWithoutRef<typeof BaseInput>;

export function Input({ className, style, ...props }: InputProps) {
  return (
    <BaseInput
      className={mergeBaseClassName(
        'hugo-focus-ring hugo-transition w-full border disabled:opacity-50 disabled:cursor-not-allowed',
        className,
      )}
      style={{
        minHeight: 'var(--hugo-control-height-md, 36px)',
        paddingLeft: 'var(--hugo-input-padding-x, 14px)',
        paddingRight: 'var(--hugo-input-padding-x, 14px)',
        paddingTop: 'var(--hugo-input-padding-y, 8px)',
        paddingBottom: 'var(--hugo-input-padding-y, 8px)',
        boxSizing: 'border-box',
        borderRadius: 'var(--hugo-radius-md)',
        backgroundColor: 'var(--hugo-fill-subtle)',
        color: 'var(--hugo-ink-primary)',
        borderColor: 'var(--hugo-fill-border-strong)',
        fontSize: 'var(--hugo-type-body-size)',
        fontFamily: 'var(--hugo-type-font-sans)',
        ...style,
      }}
      {...props}
    />
  );
}

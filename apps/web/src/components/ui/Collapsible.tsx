import { Collapsible as BaseCollapsible } from '@base-ui/react/collapsible';
import { mergeBaseClassName } from './cn';

export const CollapsibleRoot = BaseCollapsible.Root;

export function CollapsibleTrigger({
  className,
  ...props
}: React.ComponentPropsWithoutRef<typeof BaseCollapsible.Trigger>) {
  return (
    <BaseCollapsible.Trigger
      className={mergeBaseClassName(
        'hugo-focus-ring hugo-transition w-full text-left cursor-pointer',
        className,
      )}
      {...props}
    />
  );
}

export function CollapsiblePanel({
  className,
  ...props
}: React.ComponentPropsWithoutRef<typeof BaseCollapsible.Panel>) {
  return (
    <BaseCollapsible.Panel
      className={mergeBaseClassName('overflow-hidden', className)}
      {...props}
    />
  );
}

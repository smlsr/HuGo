import { Tabs as BaseTabs } from '@base-ui/react/tabs';
import { mergeBaseClassName } from './cn';

export const TabsRoot = BaseTabs.Root;
export const TabsPanel = BaseTabs.Panel;

export function TabsList({
  className,
  style,
  ...props
}: React.ComponentPropsWithoutRef<typeof BaseTabs.List>) {
  return (
    <BaseTabs.List
      className={mergeBaseClassName('inline-flex items-center gap-1 border-b', className)}
      style={{ borderColor: 'var(--hugo-fill-border)', ...style }}
      {...props}
    />
  );
}

export function TabsTab({
  className,
  style,
  ...props
}: React.ComponentPropsWithoutRef<typeof BaseTabs.Tab>) {
  return (
    <BaseTabs.Tab
      className={mergeBaseClassName(
        'hugo-focus-ring hugo-transition px-3 py-2 text-sm font-medium cursor-pointer border-b-2 border-transparent data-[active]:border-current',
        className,
      )}
      style={{
        color: 'var(--hugo-ink-primary)',
        minHeight: 'var(--hugo-control-height-md)',
        ...style,
      }}
      {...props}
    />
  );
}

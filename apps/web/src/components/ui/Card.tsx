import type { HTMLAttributes } from 'react';
import { cn } from './cn';

export function Card({ className, style, ...props }: HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      className={cn('border p-4', className)}
      style={{
        backgroundColor: 'var(--hugo-surface-card)',
        borderColor: 'var(--hugo-fill-border)',
        borderRadius: 'var(--hugo-radius-lg)',
        color: 'var(--hugo-ink-primary)',
        ...style,
      }}
      {...props}
    />
  );
}

export function CardHeader({ className, ...props }: HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      className={cn('mb-3 flex flex-wrap items-start justify-between gap-2', className)}
      {...props}
    />
  );
}

export function CardTitle({ className, style, ...props }: HTMLAttributes<HTMLHeadingElement>) {
  return (
    <h3
      className={cn('m-0', className)}
      style={{
        fontSize: 'var(--hugo-type-title-size)',
        lineHeight: 'var(--hugo-type-title-line-height)',
        fontWeight: 'var(--hugo-type-title-weight)',
        color: 'var(--hugo-ink-primary)',
        ...style,
      }}
      {...props}
    />
  );
}

export function CardDescription({ className, style, ...props }: HTMLAttributes<HTMLParagraphElement>) {
  return (
    <p
      className={cn('m-0', className)}
      style={{
        fontSize: 'var(--hugo-type-body-size)',
        lineHeight: 'var(--hugo-type-body-line-height)',
        color: 'var(--hugo-ink-secondary)',
        ...style,
      }}
      {...props}
    />
  );
}

export function CardContent({ className, ...props }: HTMLAttributes<HTMLDivElement>) {
  return <div className={cn('space-y-2', className)} {...props} />;
}

export function CardFooter({ className, style, ...props }: HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      className={cn('mt-4 flex flex-wrap items-center gap-2 pt-3 border-t', className)}
      style={{
        borderColor: 'var(--hugo-fill-border)',
        ...style,
      }}
      {...props}
    />
  );
}

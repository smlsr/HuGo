export function cn(...parts: Array<string | false | null | undefined>): string {
  return parts.filter(Boolean).join(' ');
}

export type BaseClassName<TState> = string | ((state: TState) => string | undefined);

export function mergeBaseClassName<TState>(
  base: string,
  extra?: BaseClassName<TState>,
): BaseClassName<TState> {
  if (typeof extra === 'function') {
    return (state: TState) => cn(base, extra(state));
  }
  return cn(base, extra);
}

import { useEffect, useRef, useState, type KeyboardEvent as ReactKeyboardEvent } from 'react';
import type { AuthUser } from '../app/auth';
import { StatusPill } from '../components/ui';
import {
  formatAccountMembershipLabel,
  formatUserDisplayName,
  formatUserInitials,
  getWorkspaceModeMetadata,
  type AccountContextSummary,
  type WorkspaceMode,
} from './modes';

export interface WorkspaceModeSwitcherProps {
  readonly user: AuthUser | null;
  readonly accountContext: AccountContextSummary;
  readonly activeMode: WorkspaceMode;
  readonly eligibleModes: readonly WorkspaceMode[];
  readonly onSelectMode: (mode: WorkspaceMode) => void;
  readonly onOpenUserSettings: () => void;
  readonly inUserSettingsMode?: boolean;
}

function GearIcon() {
  return (
    <svg
      width="16"
      height="16"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <circle cx="12" cy="12" r="3" />
      <path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9c.26.604.852.997 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z" />
    </svg>
  );
}

function ChevronUpIcon({ open }: { readonly open: boolean }) {
  return (
    <svg
      width="14"
      height="14"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      style={{
        transform: open ? 'rotate(180deg)' : 'rotate(0deg)',
        transition: 'transform var(--hugo-motion-fast) ease-out',
      }}
    >
      <polyline points="18 15 12 9 6 15" />
    </svg>
  );
}

/**
 * Bottom-left sidebar identity bar with:
 * - User display name + `Individual` vs `<Org Name> · Member` badge
 * - Upward-opening mode picker when the caller is eligible for 2+ workspace modes
 * - Full WAI-ARIA keyboard navigation (ArrowUp/ArrowDown/Home/End/Escape + focus restore)
 * - Lower-left User Mode Settings gear icon (rendered strictly in `user` mode)
 */
export function WorkspaceModeSwitcher({
  user,
  accountContext,
  activeMode,
  eligibleModes,
  onSelectMode,
  onOpenUserSettings,
  inUserSettingsMode = false,
}: WorkspaceModeSwitcherProps) {
  const [menuOpen, setMenuOpen] = useState(false);
  const containerRef = useRef<HTMLDivElement | null>(null);
  const triggerRef = useRef<HTMLButtonElement | null>(null);
  const optionRefs = useRef<Partial<Record<WorkspaceMode, HTMLButtonElement | null>>>({});

  const canSwitchModes = eligibleModes.length >= 2;
  const activeMeta = getWorkspaceModeMetadata(activeMode);
  const displayName = formatUserDisplayName(user);
  const initials = formatUserInitials(displayName);
  const membershipLabel = formatAccountMembershipLabel(accountContext, eligibleModes);

  const activeModeRef = useRef(activeMode);
  const eligibleModesRef = useRef(eligibleModes);
  activeModeRef.current = activeMode;
  eligibleModesRef.current = eligibleModes;

  useEffect(() => {
    if (!menuOpen) return;
    // Focus active option once when the menu opens; do not snap focus back on unrelated re-renders.
    const currentActive = activeModeRef.current;
    const currentEligible = eligibleModesRef.current;
    const focusTarget =
      optionRefs.current[currentActive] ??
      (currentEligible[0] ? optionRefs.current[currentEligible[0]] : null);
    focusTarget?.focus();

    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        setMenuOpen(false);
        triggerRef.current?.focus();
      }
    };
    const handlePointerDown = (event: MouseEvent) => {
      if (
        containerRef.current &&
        event.target instanceof Node &&
        !containerRef.current.contains(event.target)
      ) {
        setMenuOpen(false);
      }
    };
    document.addEventListener('keydown', handleKeyDown);
    document.addEventListener('mousedown', handlePointerDown);
    return () => {
      document.removeEventListener('keydown', handleKeyDown);
      document.removeEventListener('mousedown', handlePointerDown);
    };
  }, [menuOpen]);

  // Close the menu if eligible modes drop below 2.
  useEffect(() => {
    if (!canSwitchModes && menuOpen) {
      setMenuOpen(false);
    }
  }, [canSwitchModes, menuOpen]);

  const handleOptionKeyDown = (
    event: ReactKeyboardEvent<HTMLButtonElement>,
    currentIndex: number,
  ) => {
    if (eligibleModes.length === 0) return;
    let nextIndex: number | null = null;
    if (event.key === 'ArrowDown') {
      nextIndex = (currentIndex + 1) % eligibleModes.length;
    } else if (event.key === 'ArrowUp') {
      nextIndex = (currentIndex - 1 + eligibleModes.length) % eligibleModes.length;
    } else if (event.key === 'Home') {
      nextIndex = 0;
    } else if (event.key === 'End') {
      nextIndex = eligibleModes.length - 1;
    }
    if (nextIndex === null) return;
    event.preventDefault();
    const targetMode = eligibleModes[nextIndex];
    if (targetMode) {
      optionRefs.current[targetMode]?.focus();
    }
  };

  const identityBody = (
    <div className="flex min-w-0 flex-1 items-center gap-2.5 text-left">
      <span
        aria-hidden="true"
        className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-full text-xs font-semibold"
        style={{
          backgroundColor: activeMeta.accentVar,
          color: 'var(--hugo-ink-inverse)',
        }}
      >
        {initials}
      </span>
      <div className="min-w-0 flex-1">
        <div
          data-testid="shell-user-name"
          className="truncate text-sm font-semibold leading-tight"
          style={{ color: 'var(--hugo-ink-primary)' }}
        >
          {displayName}
        </div>
        <div
          data-testid="shell-user-membership"
          className="truncate text-xs leading-tight"
          style={{ color: 'var(--hugo-ink-muted)' }}
        >
          {membershipLabel}
        </div>
        <div className="mt-1 flex items-center gap-1.5">
          <span
            aria-hidden="true"
            className="inline-block h-2 w-2 shrink-0 rounded-full"
            style={{ backgroundColor: activeMeta.accentVar }}
          />
          <span
            data-testid="shell-current-mode-label"
            className="truncate text-xs font-semibold"
            style={{ color: activeMeta.accentVar }}
          >
            {activeMeta.label} Mode
          </span>
        </div>
      </div>
    </div>
  );

  return (
    <div
      ref={containerRef}
      data-testid="shell-identity-footer"
      className="relative mt-auto border-t p-3"
      style={{
        borderColor: 'var(--hugo-fill-border)',
        backgroundColor: 'var(--hugo-surface-elevated)',
      }}
    >
      {canSwitchModes && menuOpen && (
        <div
          role="menu"
          aria-label="Switch workspace mode"
          data-testid="mode-switcher-menu"
          data-direction="up"
          className="absolute bottom-full left-3 right-3 z-50 mb-2 space-y-1 border p-2 shadow-xl"
          style={{
            backgroundColor: 'var(--hugo-surface-elevated)',
            borderColor: 'var(--hugo-fill-border-strong)',
            borderRadius: 'var(--hugo-radius-lg)',
          }}
        >
          <div
            className="px-2 py-1 text-xs font-semibold uppercase tracking-wide"
            style={{ color: 'var(--hugo-ink-muted)' }}
          >
            Switch workspace mode
          </div>
          {eligibleModes.map((mode, index) => {
            const meta = getWorkspaceModeMetadata(mode);
            const selected = mode === activeMode;
            return (
              <button
                key={mode}
                ref={(el) => {
                  optionRefs.current[mode] = el;
                }}
                type="button"
                role="menuitemradio"
                aria-checked={selected}
                data-testid={`mode-option-${mode}`}
                onClick={() => {
                  setMenuOpen(false);
                  onSelectMode(mode);
                }}
                onKeyDown={(event) => handleOptionKeyDown(event, index)}
                className="hugo-focus-ring hugo-transition flex w-full cursor-pointer flex-col gap-1 border text-left"
                style={{
                  borderRadius: 'var(--hugo-radius-md)',
                  paddingInline: '14px',
                  paddingBlock: '8px',
                  borderColor: selected ? meta.accentVar : 'var(--hugo-fill-border)',
                  backgroundColor: selected
                    ? meta.surfaceTintVar
                    : 'var(--hugo-fill-subtle)',
                  color: 'var(--hugo-ink-primary)',
                }}
              >
                <div className="flex items-center justify-between gap-2">
                  <span className="flex items-center gap-1.5 text-sm font-semibold">
                    <span
                      aria-hidden="true"
                      className="inline-block h-2.5 w-2.5 rounded-full"
                      style={{ backgroundColor: meta.accentVar }}
                    />
                    <span>{meta.label}</span>
                  </span>
                  {selected && (
                    <StatusPill tone={meta.statusTone} label="Active" />
                  )}
                </div>
                <span
                  className="text-xs leading-snug"
                  style={{ color: 'var(--hugo-ink-secondary)' }}
                >
                  {meta.description}
                </span>
              </button>
            );
          })}
        </div>
      )}

      <div className="flex items-center gap-2">
        {canSwitchModes ? (
          <button
            ref={triggerRef}
            type="button"
            data-testid="mode-switcher-trigger"
            aria-haspopup="menu"
            aria-expanded={menuOpen}
            aria-label={`Switch workspace mode (current: ${activeMeta.label})`}
            onClick={() => setMenuOpen((prev) => !prev)}
            className="hugo-focus-ring hugo-transition flex min-w-0 flex-1 cursor-pointer items-center justify-between gap-2 border"
            style={{
              borderRadius: 'var(--hugo-radius-md)',
              paddingInline: '14px',
              paddingBlock: '8px',
              borderColor: menuOpen ? activeMeta.accentVar : 'var(--hugo-fill-border-strong)',
              backgroundColor: 'var(--hugo-surface-card)',
              color: 'var(--hugo-ink-primary)',
            }}
          >
            {identityBody}
            <span
              className="shrink-0"
              style={{ color: 'var(--hugo-ink-secondary)' }}
            >
              <ChevronUpIcon open={menuOpen} />
            </span>
          </button>
        ) : (
          <div
            data-testid="shell-mode-static"
            className="flex min-w-0 flex-1 items-center border"
            style={{
              borderRadius: 'var(--hugo-radius-md)',
              paddingInline: '14px',
              paddingBlock: '8px',
              borderColor: 'var(--hugo-fill-border)',
              backgroundColor: 'var(--hugo-surface-card)',
            }}
          >
            {identityBody}
          </div>
        )}

        {activeMode === 'user' && (
          <button
            type="button"
            data-testid="user-settings-gear"
            aria-label={inUserSettingsMode ? 'Exit Settings Menu' : 'User Settings'}
            aria-pressed={inUserSettingsMode}
            title={inUserSettingsMode ? 'Back to Workspace Menu' : 'Open User Settings Menu'}
            onClick={onOpenUserSettings}
            className="hugo-focus-ring hugo-transition inline-flex h-10 w-10 shrink-0 cursor-pointer items-center justify-center border"
            style={{
              borderRadius: 'var(--hugo-radius-md)',
              borderColor: inUserSettingsMode
                ? activeMeta.accentVar
                : 'var(--hugo-fill-border-strong)',
              backgroundColor: inUserSettingsMode
                ? activeMeta.surfaceTintVar
                : 'var(--hugo-fill-control)',
              color: inUserSettingsMode
                ? activeMeta.accentVar
                : 'var(--hugo-ink-primary)',
            }}
          >
            <GearIcon />
          </button>
        )}
      </div>
    </div>
  );
}

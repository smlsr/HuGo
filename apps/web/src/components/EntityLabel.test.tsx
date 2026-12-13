import fs from 'node:fs';
import path from 'node:path';
import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import { EntityLabel, formatFriendlyEntityFallback, isOpaqueEntityId } from './EntityLabel';
import { Button, Input, StatusPill } from './ui';

describe('CR-032 EntityLabel & Control Padding', () => {
  it('AC1: renders human displayName by default, exposes ID on hover, pins monospace ID on click, and reverts on second click, outside click, and Escape', async () => {
    const user = userEvent.setup();
    const rowClick = vi.fn();

    render(
      <div>
        <div data-testid="outside-area">Outside target</div>
        <div onClick={rowClick}>
          <EntityLabel
            id="bot_01J0ATLAS000000000000001"
            displayName="Atlas Ops Bot"
            testId="bot-entity"
          />
        </div>
      </div>,
    );

    const label = screen.getByTestId('bot-entity');
    expect(label).toHaveTextContent('Atlas Ops Bot');
    expect(label).toHaveAttribute('data-entity-id', 'bot_01J0ATLAS000000000000001');
    expect(label).toHaveAttribute('data-id-pinned', 'false');
    expect(label).toHaveAttribute('title', 'ID: bot_01J0ATLAS000000000000001 — click to pin');

    // Hover reveals ID tooltip
    await user.hover(label);
    const tooltip = screen.getByRole('tooltip');
    expect(tooltip).toHaveTextContent('ID: bot_01J0ATLAS000000000000001');

    await user.unhover(label);
    expect(screen.queryByRole('tooltip')).not.toBeInTheDocument();

    // First click pins the raw ID without propagating to enclosing row handler
    await user.click(label);
    expect(rowClick).not.toHaveBeenCalled();
    expect(label).toHaveTextContent('bot_01J0ATLAS000000000000001');
    expect(label).toHaveAttribute('data-id-pinned', 'true');
    expect(label).toHaveAttribute('aria-pressed', 'true');
    expect(label.style.fontFamily).toContain('--hugo-type-font-mono');
    expect(label.style.paddingLeft).toContain('12px');
    expect(label.style.paddingRight).toContain('12px');

    // Second click reverts back to displayName
    await user.click(label);
    expect(label).toHaveTextContent('Atlas Ops Bot');
    expect(label).toHaveAttribute('data-id-pinned', 'false');

    // Click to pin again, then outside click reverts back to displayName
    await user.click(label);
    expect(label).toHaveTextContent('bot_01J0ATLAS000000000000001');
    await user.click(screen.getByTestId('outside-area'));
    expect(label).toHaveTextContent('Atlas Ops Bot');
    expect(label).toHaveAttribute('data-id-pinned', 'false');

    // Click to pin again, then Escape reverts back to displayName
    await user.click(label);
    expect(label).toHaveTextContent('bot_01J0ATLAS000000000000001');
    await user.keyboard('{Escape}');
    expect(label).toHaveTextContent('Atlas Ops Bot');
    expect(label).toHaveAttribute('data-id-pinned', 'false');
  });

  it('AC1: resets pinned state automatically when entity id prop changes', async () => {
    const user = userEvent.setup();
    const { rerender } = render(
      <EntityLabel
        id="bot_01J0ATLAS000000000000001"
        displayName="Atlas Ops Bot"
        testId="reused-entity"
      />,
    );

    const el = screen.getByTestId('reused-entity');
    await user.click(el);
    expect(el).toHaveAttribute('data-id-pinned', 'true');
    expect(el).toHaveTextContent('bot_01J0ATLAS000000000000001');

    rerender(
      <EntityLabel
        id="bot_01J0SCOUT000000000000002"
        displayName="Scout Bot"
        testId="reused-entity"
      />,
    );
    expect(el).toHaveAttribute('data-id-pinned', 'false');
    expect(el).toHaveTextContent('Scout Bot');

    // Returning to the original id stays unpinned instead of re-pinning stale state
    rerender(
      <EntityLabel
        id="bot_01J0ATLAS000000000000001"
        displayName="Atlas Ops Bot"
        testId="reused-entity"
      />,
    );
    expect(el).toHaveAttribute('data-id-pinned', 'false');
    expect(el).toHaveTextContent('Atlas Ops Bot');
  });

  it('AC1: formats clean friendly fallback when displayName is missing or identical to a UUID/opaque ID, and supports nested mode inside clickable buttons', async () => {
    const user = userEvent.setup();
    const outerClick = vi.fn();

    render(
      <div>
        <EntityLabel
          id="550e8400-e29b-41d4-a716-446655440000"
          displayName="550e8400-e29b-41d4-a716-446655440000"
          testId="uuid-entity"
        />
        <EntityLabel
          id="usr_01J0OWNER00000000000001"
          fallbackLabel="Workspace Owner"
          testId="fallback-entity"
        />
        <button type="button" onClick={outerClick} data-testid="outer-row-btn">
          Row{' '}
          <EntityLabel
            id="bot_01J0NESTED0000000000001"
            displayName="Scout"
            testId="nested-entity"
            nested
          />
        </button>
      </div>,
    );

    const uuidEl = screen.getByTestId('uuid-entity');
    expect(uuidEl).toHaveTextContent('Record (550e8400…)');
    expect(uuidEl).toHaveAttribute('data-entity-id', '550e8400-e29b-41d4-a716-446655440000');

    const fallbackEl = screen.getByTestId('fallback-entity');
    expect(fallbackEl).toHaveTextContent('Workspace Owner (…000001)');

    const nestedEl = screen.getByTestId('nested-entity');
    expect(nestedEl.tagName).toBe('SPAN');
    expect(nestedEl).not.toHaveAttribute('role');
    expect(nestedEl).not.toHaveAttribute('tabindex');
    await user.click(nestedEl);
    expect(outerClick).not.toHaveBeenCalled();
    expect(nestedEl).toHaveTextContent('bot_01J0NESTED0000000000001');

    // Non-opaque IDs and snake_case keys are NOT misclassified or hidden behind fallbackLabel
    expect(isOpaqueEntityId('user_management')).toBe(false);
    expect(isOpaqueEntityId('daily_heartbeat')).toBe(false);
    expect(isOpaqueEntityId('atlas')).toBe(false);
    expect(isOpaqueEntityId('bot_01J0ATLAS000000000000001')).toBe(true);
    expect(formatFriendlyEntityFallback('atlas', 'Bot')).toBe('atlas');
    expect(formatFriendlyEntityFallback('user_management', 'Policy')).toBe('user_management');
    expect(formatFriendlyEntityFallback('01J0SEED0000000000000B0T01', 'Bot')).toBe('Bot (…0B0T01)');
    expect(formatFriendlyEntityFallback('01J0SEED0000000000000B0T02', 'Bot')).toBe('Bot (…0B0T02)');
  });

  it('AC3: enforces generous symmetric horizontal padding on Button (sm/md/lg), Input, StatusPill, and global CSS rules', () => {
    render(
      <div>
        <Button size="sm" variant="outline" data-testid="btn-pause">
          Pause
        </Button>
        <Button size="sm" variant="primary" data-testid="btn-run-now">
          Run now
        </Button>
        <Button size="sm" variant="danger" data-testid="btn-delete">
          Delete
        </Button>
        <Button size="md" variant="default" data-testid="btn-md">
          Standard action
        </Button>
        <Button size="lg" variant="primary" data-testid="btn-lg">
          Primary CTA
        </Button>
        <Input data-testid="oval-input" placeholder="Search workspace…" className="hugo-input-oval" />
        <StatusPill data-testid="status-chip" tone="ok" label="Active" />
      </div>,
    );

    for (const id of ['btn-pause', 'btn-run-now', 'btn-delete']) {
      const btn = screen.getByTestId(id);
      expect(btn.style.paddingLeft).toBe('var(--hugo-control-padding-x-sm, 14px)');
      expect(btn.style.paddingRight).toBe('var(--hugo-control-padding-x-sm, 14px)');
      expect(btn.style.paddingTop).toBe('6px');
      expect(btn.style.paddingBottom).toBe('6px');
      expect(btn.style.whiteSpace).toBe('nowrap');
      expect(btn.style.boxSizing).toBe('border-box');
    }

    const mdBtn = screen.getByTestId('btn-md');
    expect(mdBtn.style.paddingLeft).toBe('var(--hugo-control-padding-x-md, 16px)');
    expect(mdBtn.style.paddingRight).toBe('var(--hugo-control-padding-x-md, 16px)');
    expect(mdBtn.style.paddingTop).toBe('8px');
    expect(mdBtn.style.paddingBottom).toBe('8px');

    const lgBtn = screen.getByTestId('btn-lg');
    expect(lgBtn.style.paddingLeft).toBe('var(--hugo-control-padding-x-lg, 20px)');
    expect(lgBtn.style.paddingRight).toBe('var(--hugo-control-padding-x-lg, 20px)');

    const input = screen.getByTestId('oval-input');
    expect(input).toHaveClass('hugo-input');
    expect(input).toHaveClass('hugo-input-oval');
    // Input delegates padding & border-radius to CSS classes so utility/oval/icon overrides win
    expect(input.style.paddingLeft).toBe('');
    expect(input.style.paddingRight).toBe('');
    expect(input.style.borderRadius).toBe('');

    const pill = screen.getByTestId('status-chip');
    expect(pill).toHaveClass('hugo-pill');
    expect(pill.style.paddingLeft).toBe('var(--hugo-pill-padding-x, 12px)');
    expect(pill.style.paddingRight).toBe('var(--hugo-pill-padding-x, 12px)');
    expect(pill.style.paddingTop).toBe('var(--hugo-pill-padding-y, 4px)');
    expect(pill.style.paddingBottom).toBe('var(--hugo-pill-padding-y, 4px)');
    expect(pill.style.gap).toBe('6px');

    // Verify CSS token definitions and @layer base/@layer components rules exist in source stylesheets
    const tokensCss = fs.readFileSync(
      path.resolve(process.cwd(), 'src/components/ui/tokens.css'),
      'utf8',
    );
    expect(tokensCss).toContain('--hugo-control-padding-x-sm: 14px;');
    expect(tokensCss).toContain('--hugo-control-padding-x-md: 16px;');
    expect(tokensCss).toContain('--hugo-control-padding-x-lg: 20px;');
    expect(tokensCss).toContain('--hugo-input-padding-x: 14px;');
    expect(tokensCss).toContain('--hugo-pill-padding-x: 12px;');
    expect(tokensCss).toContain('@layer components');
    expect(tokensCss).toContain('.hugo-input {');
    expect(tokensCss).toContain('.hugo-input-oval {');
    expect(tokensCss).toContain('.hugo-input-with-icon {');

    const indexCss = fs.readFileSync(path.resolve(process.cwd(), 'src/index.css'), 'utf8');
    expect(indexCss).toContain('@layer base');
    expect(indexCss).toContain('padding-inline: var(--hugo-input-padding-x, 14px)');
    expect(indexCss).toContain('padding-inline: var(--hugo-control-padding-x-sm, 14px)');
  });
});

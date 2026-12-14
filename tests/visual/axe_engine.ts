// Ticket: VER-A11Y-VISUAL
import fs from 'node:fs';
import { createRequire } from 'node:module';
import path from 'node:path';
import type { Page } from '@playwright/test';
import { REPO_ROOT } from './screens.js';

export type AxeImpact = 'minor' | 'moderate' | 'serious' | 'critical';

export interface AxeNodeResult {
  readonly html: string;
  readonly target: readonly string[];
  readonly failureSummary: string;
}

export interface AxeViolation {
  readonly id: string;
  readonly impact: AxeImpact;
  readonly description: string;
  readonly help: string;
  readonly helpUrl: string;
  readonly tags: readonly string[];
  readonly nodes: readonly AxeNodeResult[];
}

export interface AxeAuditResult {
  readonly engine: 'axe-core+hugo' | 'hugo-axe-compat';
  readonly url: string;
  readonly theme: string;
  readonly violations: readonly AxeViolation[];
  readonly seriousOrCritical: readonly AxeViolation[];
  readonly passes: readonly string[];
}

let cachedAxeCoreSource: string | null | undefined;

function tryLoadAxeCoreSource(): string | null {
  if (cachedAxeCoreSource !== undefined) {
    return cachedAxeCoreSource;
  }
  const candidatePackageJson = [
    path.join(REPO_ROOT, 'tests', 'playwright', 'package.json'),
    path.join(REPO_ROOT, 'apps', 'web', 'package.json'),
    path.join(REPO_ROOT, 'package.json'),
  ];
  for (const pkgPath of candidatePackageJson) {
    if (!fs.existsSync(pkgPath)) continue;
    try {
      const req = createRequire(pkgPath);
      const axePkg = req('axe-core') as { source?: string };
      if (typeof axePkg?.source === 'string' && axePkg.source.length > 0) {
        cachedAxeCoreSource = axePkg.source;
        return cachedAxeCoreSource;
      }
    } catch {
      // Optional dependency; built-in WCAG 2.1 AA + HUGO rule engine always runs.
    }
  }
  cachedAxeCoreSource = null;
  return null;
}

export async function runAxeAudit(page: Page): Promise<AxeAuditResult> {
  const violations: AxeViolation[] = [];
  const passes = new Set<string>();
  let engine: AxeAuditResult['engine'] = 'hugo-axe-compat';

  const axeSource = tryLoadAxeCoreSource();
  if (axeSource) {
    engine = 'axe-core+hugo';
    const hasAxe = await page.evaluate(() => Boolean((window as unknown as { axe?: unknown }).axe));
    if (!hasAxe) {
      await page.addScriptTag({ content: axeSource });
    }
    const axeRun = await page.evaluate(async () => {
      const axe = (window as unknown as {
        axe: {
          run: (
            context: Document,
            options: { runOnly: { type: string; values: string[] } },
          ) => Promise<{
            violations: Array<{
              id: string;
              impact?: string | null;
              description: string;
              help: string;
              helpUrl: string;
              tags: string[];
              nodes: Array<{ html: string; target: string[]; failureSummary?: string }>;
            }>;
            passes: Array<{ id: string }>;
          }>;
        };
      }).axe;
      return axe.run(document, {
        runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa'] },
      });
    });

    for (const pass of axeRun.passes) {
      passes.add(pass.id);
    }
    for (const v of axeRun.violations) {
      const impact = (v.impact ?? 'moderate') as AxeImpact;
      violations.push({
        id: v.id,
        impact,
        description: v.description,
        help: v.help,
        helpUrl: v.helpUrl,
        tags: v.tags,
        nodes: v.nodes.map((n) => ({
          html: n.html,
          target: n.target,
          failureSummary: n.failureSummary ?? v.help,
        })),
      });
    }
  }

  const builtin = await page.evaluate(() => {
    interface NodeIssue {
      html: string;
      target: string[];
      failureSummary: string;
    }
    interface RuleResult {
      id: string;
      impact: 'minor' | 'moderate' | 'serious' | 'critical';
      description: string;
      help: string;
      helpUrl: string;
      tags: string[];
      nodes: NodeIssue[];
    }

    const toSelector = (el: Element): string => {
      const testId = el.getAttribute('data-testid');
      if (testId) return `[data-testid="${testId}"]`;
      if (el.id) return `#${el.id}`;
      const tag = el.tagName.toLowerCase();
      const role = el.getAttribute('role');
      return role ? `${tag}[role="${role}"]` : tag;
    };

    const isElementHidden = (el: Element): boolean => {
      const style = window.getComputedStyle(el);
      if (style.display === 'none' || style.visibility === 'hidden' || Number(style.opacity) === 0) {
        return true;
      }
      if (el.closest('[hidden], [aria-hidden="true"]')) {
        return true;
      }
      const rect = el.getBoundingClientRect();
      return rect.width === 0 && rect.height === 0;
    };

    const isVisuallyClippedToHidden = (el: Element): boolean => {
      const style = window.getComputedStyle(el);
      const rect = el.getBoundingClientRect();
      if (style.display === 'none' || style.visibility === 'hidden' || Number(style.opacity) === 0) {
        return true;
      }
      if (parseFloat(style.fontSize) <= 0) {
        return true;
      }
      if (
        (rect.width <= 1 && rect.height <= 1 && style.overflow === 'hidden') ||
        style.clip === 'rect(0px, 0px, 0px, 0px)' ||
        style.clipPath === 'inset(50%)'
      ) {
        return true;
      }
      return false;
    };

    const collectVisibleText = (root: Element): string => {
      const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
      const parts: string[] = [];
      let current = walker.nextNode();
      while (current) {
        const text = (current.textContent ?? '').trim();
        if (text.length > 0) {
          const parentEl = current.parentElement;
          let hiddenAncestor = false;
          let cursor: Element | null = parentEl;
          while (cursor && cursor !== root.parentElement) {
            if (isVisuallyClippedToHidden(cursor)) {
              hiddenAncestor = true;
              break;
            }
            cursor = cursor.parentElement;
          }
          if (!hiddenAncestor) {
            parts.push(text);
          }
        }
        current = walker.nextNode();
      }
      return parts.join(' ').trim();
    };

    const parseRgba = (raw: string): [number, number, number, number] | null => {
      const m = /^rgba?\(\s*([\d.]+)[,\s]+([\d.]+)[,\s]+([\d.]+)(?:[\s,/]+([\d.]+))?\s*\)$/i.exec(
        raw.trim(),
      );
      if (!m) return null;
      return [
        Number(m[1]),
        Number(m[2]),
        Number(m[3]),
        m[4] !== undefined ? Number(m[4]) : 1,
      ];
    };

    const compositeOver = (
      fg: [number, number, number, number],
      bg: [number, number, number],
    ): [number, number, number] => {
      const a = Math.max(0, Math.min(1, fg[3]));
      return [
        Math.round(fg[0] * a + bg[0] * (1 - a)),
        Math.round(fg[1] * a + bg[1] * (1 - a)),
        Math.round(fg[2] * a + bg[2] * (1 - a)),
      ];
    };

    const resolveEffectiveBg = (el: Element): [number, number, number] => {
      const layers: Array<[number, number, number, number]> = [];
      let cur: Element | null = el;
      while (cur) {
        const parsed = parseRgba(window.getComputedStyle(cur).backgroundColor);
        if (parsed && parsed[3] > 0) {
          layers.push(parsed);
          if (parsed[3] >= 0.999) break;
        }
        cur = cur.parentElement;
      }
      let base: [number, number, number] = [15, 17, 21];
      for (let i = layers.length - 1; i >= 0; i -= 1) {
        base = compositeOver(layers[i]!, base);
      }
      return base;
    };

    const relativeLuminance = (rgb: [number, number, number]): number => {
      const toLinear = (c: number): number => {
        const s = c / 255;
        return s <= 0.03928 ? s / 12.92 : Math.pow((s + 0.055) / 1.055, 2.4);
      };
      return 0.2126 * toLinear(rgb[0]) + 0.7152 * toLinear(rgb[1]) + 0.0722 * toLinear(rgb[2]);
    };

    const contrastRatio = (
      c1: [number, number, number],
      c2: [number, number, number],
    ): number => {
      const l1 = relativeLuminance(c1);
      const l2 = relativeLuminance(c2);
      const lighter = Math.max(l1, l2);
      const darker = Math.min(l1, l2);
      return (lighter + 0.05) / (darker + 0.05);
    };

    const getAccessibleName = (el: Element): string => {
      const ariaLabel = el.getAttribute('aria-label')?.trim();
      if (ariaLabel) return ariaLabel;
      const labelledBy = el.getAttribute('aria-labelledby')?.trim();
      if (labelledBy) {
        const text = labelledBy
          .split(/\s+/)
          .map((id) => document.getElementById(id)?.textContent?.trim() ?? '')
          .filter(Boolean)
          .join(' ');
        if (text) return text;
      }
      const imgAlt = el.querySelector('img[alt]')?.getAttribute('alt')?.trim();
      const text = (el.textContent ?? '').trim();
      if (text) return text;
      if (imgAlt) return imgAlt;
      const title = el.getAttribute('title')?.trim();
      return title ?? '';
    };

    const rules: RuleResult[] = [];
    const passedRuleIds: string[] = [];

    const recordRule = (rule: RuleResult): void => {
      if (rule.nodes.length > 0) {
        rules.push(rule);
      } else {
        passedRuleIds.push(rule.id);
      }
    };

    // 1. document-title
    recordRule({
      id: 'document-title',
      impact: 'serious',
      description: 'Documents must have a non-empty <title> element.',
      help: 'Provide a descriptive document title.',
      helpUrl: 'https://dequeuniversity.com/rules/axe/4.10/document-title',
      tags: ['wcag2a', 'wcag242'],
      nodes:
        document.title.trim().length > 0
          ? []
          : [
              {
                html: document.head?.outerHTML.slice(0, 120) ?? '<head></head>',
                target: ['html'],
                failureSummary: 'Document does not have a non-empty <title> element.',
              },
            ],
    });

    // 2. html-has-lang
    const lang = document.documentElement.getAttribute('lang')?.trim() ?? '';
    recordRule({
      id: 'html-has-lang',
      impact: 'serious',
      description: '<html> element must have a valid lang attribute.',
      help: 'Set a non-empty lang attribute on <html>.',
      helpUrl: 'https://dequeuniversity.com/rules/axe/4.10/html-has-lang',
      tags: ['wcag2a', 'wcag311'],
      nodes:
        lang.length > 0
          ? []
          : [
              {
                html: '<html>',
                target: ['html'],
                failureSummary: 'The <html> element does not have a lang attribute.',
              },
            ],
    });

    // 3. button-name
    const buttonIssues: NodeIssue[] = [];
    for (const el of Array.from(document.querySelectorAll('button, [role="button"]'))) {
      if (isElementHidden(el)) continue;
      if (!getAccessibleName(el)) {
        buttonIssues.push({
          html: el.outerHTML.slice(0, 200),
          target: [toSelector(el)],
          failureSummary: 'Button has no discernible accessible text.',
        });
      }
    }
    recordRule({
      id: 'button-name',
      impact: 'critical',
      description: 'Buttons must have discernible text.',
      help: 'Provide visible text or aria-label on every button.',
      helpUrl: 'https://dequeuniversity.com/rules/axe/4.10/button-name',
      tags: ['wcag2a', 'wcag412'],
      nodes: buttonIssues,
    });

    // 4. link-name
    const linkIssues: NodeIssue[] = [];
    for (const el of Array.from(document.querySelectorAll('a[href], [role="link"]'))) {
      if (isElementHidden(el)) continue;
      if (!getAccessibleName(el)) {
        linkIssues.push({
          html: el.outerHTML.slice(0, 200),
          target: [toSelector(el)],
          failureSummary: 'Link has no discernible accessible text.',
        });
      }
    }
    recordRule({
      id: 'link-name',
      impact: 'serious',
      description: 'Links must have discernible text.',
      help: 'Provide visible text or aria-label on every link.',
      helpUrl: 'https://dequeuniversity.com/rules/axe/4.10/link-name',
      tags: ['wcag2a', 'wcag244', 'wcag412'],
      nodes: linkIssues,
    });

    // 5. image-alt
    const imageIssues: NodeIssue[] = [];
    for (const img of Array.from(document.querySelectorAll('img'))) {
      if (isElementHidden(img)) continue;
      const role = img.getAttribute('role');
      if (role === 'presentation' || role === 'none') continue;
      if (img.getAttribute('alt') === null) {
        imageIssues.push({
          html: img.outerHTML.slice(0, 200),
          target: [toSelector(img)],
          failureSummary: 'Image is missing an alt attribute.',
        });
      }
    }
    recordRule({
      id: 'image-alt',
      impact: 'critical',
      description: 'Images must have alternate text.',
      help: 'Add an alt attribute to every non-decorative <img>.',
      helpUrl: 'https://dequeuniversity.com/rules/axe/4.10/image-alt',
      tags: ['wcag2a', 'wcag111'],
      nodes: imageIssues,
    });

    // 6. label (form controls)
    const labelIssues: NodeIssue[] = [];
    const formControls = document.querySelectorAll(
      'input:not([type="hidden"]):not([type="submit"]):not([type="button"]):not([type="reset"]), select, textarea',
    );
    for (const ctrl of Array.from(formControls)) {
      if (isElementHidden(ctrl)) continue;
      const hasAria =
        Boolean(ctrl.getAttribute('aria-label')?.trim()) ||
        Boolean(ctrl.getAttribute('aria-labelledby')?.trim());
      const wrappingLabel = Boolean(ctrl.closest('label'));
      const id = ctrl.getAttribute('id');
      const linkedLabel = id ? Boolean(document.querySelector(`label[for="${CSS.escape(id)}"]`)) : false;
      if (!hasAria && !wrappingLabel && !linkedLabel) {
        labelIssues.push({
          html: ctrl.outerHTML.slice(0, 200),
          target: [toSelector(ctrl)],
          failureSummary: 'Form element does not have an associated label.',
        });
      }
    }
    recordRule({
      id: 'label',
      impact: 'critical',
      description: 'Form elements must have labels.',
      help: 'Associate every form input with a <label> or aria-label.',
      helpUrl: 'https://dequeuniversity.com/rules/axe/4.10/label',
      tags: ['wcag2a', 'wcag412'],
      nodes: labelIssues,
    });

    // 7. duplicate-id-active
    const seenIds = new Map<string, Element>();
    const dupIdIssues: NodeIssue[] = [];
    for (const el of Array.from(document.querySelectorAll('[id]'))) {
      const id = el.id;
      if (!id) continue;
      if (seenIds.has(id)) {
        dupIdIssues.push({
          html: el.outerHTML.slice(0, 200),
          target: [toSelector(el)],
          failureSummary: `Duplicate element id "${id}" detected.`,
        });
      } else {
        seenIds.set(id, el);
      }
    }
    recordRule({
      id: 'duplicate-id-active',
      impact: 'serious',
      description: 'IDs of active and referenced elements must be unique.',
      help: 'Ensure every id attribute is unique within the document.',
      helpUrl: 'https://dequeuniversity.com/rules/axe/4.10/duplicate-id-active',
      tags: ['wcag2a', 'wcag411'],
      nodes: dupIdIssues,
    });

    // 8. aria-hidden-focus
    const hiddenFocusIssues: NodeIssue[] = [];
    for (const hiddenRegion of Array.from(document.querySelectorAll('[aria-hidden="true"]'))) {
      const focusable = hiddenRegion.querySelectorAll(
        'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])',
      );
      for (const el of Array.from(focusable)) {
        hiddenFocusIssues.push({
          html: el.outerHTML.slice(0, 200),
          target: [toSelector(el)],
          failureSummary: 'Focusable element is contained inside an aria-hidden="true" subtree.',
        });
      }
    }
    recordRule({
      id: 'aria-hidden-focus',
      impact: 'serious',
      description: 'ARIA hidden element must not contain focusable elements.',
      help: 'Remove focusable elements from aria-hidden="true" containers.',
      helpUrl: 'https://dequeuniversity.com/rules/axe/4.10/aria-hidden-focus',
      tags: ['wcag2a', 'wcag412'],
      nodes: hiddenFocusIssues,
    });

    // 9. color-contrast (WCAG 2.1 AA)
    const contrastIssues: NodeIssue[] = [];
    const textCandidates = document.querySelectorAll(
      'h1, h2, h3, h4, p, a, button, label, span[role="status"], [data-testid="ui-version"]',
    );
    for (const el of Array.from(textCandidates)) {
      if (isElementHidden(el)) continue;
      const visibleText = collectVisibleText(el);
      if (!visibleText) continue;
      const style = window.getComputedStyle(el);
      const parsedFg = parseRgba(style.color);
      if (!parsedFg) continue;
      const bgRgb = resolveEffectiveBg(el);
      const fgRgb = compositeOver(parsedFg, bgRgb);
      const ratio = contrastRatio(fgRgb, bgRgb);
      const fontSizePx = parseFloat(style.fontSize) || 14;
      const fontWeight = parseInt(style.fontWeight, 10) || 400;
      const isLargeText = fontSizePx >= 24 || (fontSizePx >= 18.66 && fontWeight >= 700);
      const minRatio = isLargeText ? 3.0 : 4.5;
      if (ratio < minRatio) {
        contrastIssues.push({
          html: el.outerHTML.slice(0, 200),
          target: [toSelector(el)],
          failureSummary: `Insufficient color contrast ${ratio.toFixed(2)}:1 (minimum ${minRatio}:1) for "${visibleText.slice(0, 40)}".`,
        });
      }
    }
    recordRule({
      id: 'color-contrast',
      impact: 'serious',
      description: 'Elements must meet minimum WCAG 2.1 AA color contrast ratio thresholds.',
      help: 'Increase foreground/background contrast to at least 4.5:1 (3:1 for large text).',
      helpUrl: 'https://dequeuniversity.com/rules/axe/4.10/color-contrast',
      tags: ['wcag2aa', 'wcag143'],
      nodes: contrastIssues,
    });

    // 10. hugo-status-not-color-alone (WCAG 1.4.1 Use of Color + SCREENS.md rule)
    const statusIssues: NodeIssue[] = [];
    const statusNodes = document.querySelectorAll(
      '[role="status"], [data-tone], [data-status], [data-testid*="status"], [data-testid*="pill"]',
    );
    for (const el of Array.from(statusNodes)) {
      if (isElementHidden(el)) continue;
      // Skip decorative aria-hidden child dots inside a compliant StatusPill container.
      if (el.getAttribute('aria-hidden') === 'true') continue;
      // Skip TanStack Router active navigation links (`<a data-status="active">`), which are not status pills.
      if (
        el.tagName === 'A' &&
        el.getAttribute('data-status') === 'active' &&
        !el.hasAttribute('data-tone') &&
        el.getAttribute('role') !== 'status'
      ) {
        continue;
      }
      const visibleText = collectVisibleText(el);
      const style = window.getComputedStyle(el);
      const parsedFg = parseRgba(style.color);
      const bgRgb = resolveEffectiveBg(el);
      const fgRgb = parsedFg ? compositeOver(parsedFg, bgRgb) : null;
      const sameColorAsBg = fgRgb !== null && contrastRatio(fgRgb, bgRgb) < 1.1;

      if (!visibleText || sameColorAsBg) {
        statusIssues.push({
          html: el.outerHTML.slice(0, 200),
          target: [toSelector(el)],
          failureSummary:
            'Status indicator conveys state by colour alone without a visible text label (WCAG 1.4.1 / HUGO SCREENS.md).',
        });
      }
    }
    recordRule({
      id: 'hugo-status-not-color-alone',
      impact: 'serious',
      description: 'Status indicators must never communicate state by colour alone.',
      help: 'Render a visible, non-empty text label alongside every status colour.',
      helpUrl: 'https://www.w3.org/WAI/WCAG21/Understanding/use-of-color.html',
      tags: ['wcag2a', 'wcag141', 'hugo-a11y'],
      nodes: statusIssues,
    });

    return {
      url: window.location.href,
      theme: document.documentElement.dataset.theme ?? 'dark',
      rules,
      passedRuleIds,
    };
  });

  const existingIds = new Set(violations.map((v) => v.id));
  for (const r of builtin.rules) {
    if (!existingIds.has(r.id)) {
      violations.push(r);
    }
  }
  for (const id of builtin.passedRuleIds) {
    passes.add(id);
  }

  const seriousOrCritical = violations.filter(
    (v) => v.impact === 'serious' || v.impact === 'critical',
  );

  return {
    engine,
    url: builtin.url,
    theme: builtin.theme,
    violations,
    seriousOrCritical,
    passes: Array.from(passes).sort(),
  };
}

export function assertNoSeriousViolations(result: AxeAuditResult, contextLabel: string): void {
  if (result.seriousOrCritical.length === 0) {
    return;
  }
  const details = result.seriousOrCritical
    .map((v) => {
      const nodes = v.nodes
        .map((n) => `    - target=${n.target.join(' ')} | ${n.failureSummary}`)
        .join('\n');
      return `  [${v.impact.toUpperCase()}] ${v.id}: ${v.help}\n${nodes}`;
    })
    .join('\n');
  throw new Error(
    `Accessibility audit failed for ${contextLabel} (theme=${result.theme}, engine=${result.engine}):\n${details}`,
  );
}

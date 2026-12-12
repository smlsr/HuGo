import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';

import {
  DEFAULT_CSS_OUT_PATH,
  DEFAULT_DART_OUT_PATH,
  DEFAULT_INPUT_PATH,
  REQUIRED_THEMES,
  buildTokens,
  cssHexToDartArgb,
  tokenNameToCssVar,
  tokenNameToDartField,
  validateTokens,
} from './build.mjs';

const pkgDir = path.dirname(fileURLToPath(import.meta.url));
const buildScriptPath = path.join(pkgDir, 'build.mjs');

function parseCssThemeBlock(cssSource, selector) {
  const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  const re = new RegExp(`${escaped}\\s*\\{([\\s\\S]*?)\\n\\}`, 'm');
  const match = cssSource.match(re);
  assert.ok(match, `expected CSS block for selector "${selector}"`);

  const vars = new Map();
  for (const line of match[1].split('\n')) {
    const trimmed = line.trim();
    if (!trimmed.startsWith('--hugo-')) continue;
    const decl = trimmed.match(/^(--hugo-[a-z0-9-]+):\s*(.+);$/);
    assert.ok(decl, `unexpected CSS declaration: ${trimmed}`);
    vars.set(decl[1], decl[2]);
  }
  return vars;
}

function parseDartThemeBlock(dartSource, dartThemeName) {
  const re = new RegExp(
    `static const HugoTokenSet ${dartThemeName} = HugoTokenSet\\(([\\s\\S]*?)\\n  \\);`,
    'm',
  );
  const match = dartSource.match(re);
  assert.ok(match, `expected Dart HugoTokenSet for "${dartThemeName}"`);

  const fields = new Map();
  for (const line of match[1].split('\n')) {
    const trimmed = line.trim();
    if (!trimmed) continue;
    const field = trimmed.match(/^([a-zA-Z0-9_]+):\s*(.+),$/);
    assert.ok(field, `unexpected Dart field assignment: ${trimmed}`);
    fields.set(field[1], field[2]);
  }
  return fields;
}

function dartValueToCanonicalCss(type, dartExpr) {
  switch (type) {
    case 'color': {
      const m = dartExpr.match(/^Color\(0x([0-9A-F]{8})\)$/);
      assert.ok(m, `invalid Dart Color literal: ${dartExpr}`);
      const argb = m[1];
      const alpha = argb.slice(0, 2);
      const rgb = argb.slice(2, 8);
      return alpha === 'FF' ? `#${rgb}` : `#${rgb}${alpha}`;
    }
    case 'dimension': {
      const n = Number(dartExpr);
      assert.ok(Number.isFinite(n), `invalid Dart double literal: ${dartExpr}`);
      return `${n}px`;
    }
    case 'duration': {
      const m = dartExpr.match(/^Duration\(milliseconds:\s*(\d+)\)$/);
      assert.ok(m, `invalid Dart Duration literal: ${dartExpr}`);
      return `${m[1]}ms`;
    }
    case 'fontWeight': {
      const n = Number(dartExpr);
      assert.ok(Number.isInteger(n), `invalid Dart int literal: ${dartExpr}`);
      return String(n);
    }
    case 'fontFamily': {
      const m = dartExpr.match(/^'(.*)'$/);
      assert.ok(m, `invalid Dart String literal: ${dartExpr}`);
      return m[1]
        .replace(/\\\$/g, '$')
        .replace(/\\'/g, "'")
        .replace(/\\\\/g, '\\');
    }
    default:
      throw new Error(`Unsupported type: ${type}`);
  }
}

test('UIF-TOKENS AC1: Dart and CSS outputs carry the same value for every token', () => {
  const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'hugo-tokens-ac1-'));
  try {
    const cssOutPath = path.join(tmpDir, 'tokens.css');
    const dartOutPath = path.join(tmpDir, 'tokens.g.dart');
    const { tokens, css, dart } = buildTokens({
      inputPath: DEFAULT_INPUT_PATH,
      cssOutPath,
      dartOutPath,
    });

    const requiredCategories = [
      'surface',
      'fill',
      'ink',
      'status',
      'identity',
      'type',
      'radius',
      'control',
      'motion',
    ];
    const presentCategories = new Set(tokens.map((t) => t.name.split('.')[0]));
    for (const cat of requiredCategories) {
      assert.ok(
        presentCategories.has(cat),
        `expected tokens.json to define category "${cat}"`,
      );
    }

    const themeSpecs = [
      { theme: 'dark', cssSelector: '[data-theme="dark"]', dartName: 'dark' },
      { theme: 'light', cssSelector: '[data-theme="light"]', dartName: 'light' },
      {
        theme: 'high-contrast',
        cssSelector: '[data-theme="high-contrast"]',
        dartName: 'highContrast',
      },
    ];

    for (const { theme, cssSelector, dartName } of themeSpecs) {
      const cssVars = parseCssThemeBlock(css, cssSelector);
      const dartFields = parseDartThemeBlock(dart, dartName);

      assert.equal(
        cssVars.size,
        tokens.length,
        `CSS ${theme} variable count must equal token count`,
      );
      assert.equal(
        dartFields.size,
        tokens.length,
        `Dart ${theme} field count must equal token count`,
      );

      for (const token of tokens) {
        const cssVar = tokenNameToCssVar(token.name);
        const dartField = tokenNameToDartField(token.name);

        assert.ok(
          cssVars.has(cssVar),
          `CSS ${theme} missing variable "${cssVar}" for token "${token.name}"`,
        );
        assert.ok(
          dartFields.has(dartField),
          `Dart ${theme} missing field "${dartField}" for token "${token.name}"`,
        );

        const cssValue = cssVars.get(cssVar);
        const dartValueAsCss = dartValueToCanonicalCss(
          token.type,
          dartFields.get(dartField),
        );
        assert.equal(
          dartValueAsCss,
          cssValue,
          `token "${token.name}" (${theme}) mismatch: Dart=${dartValueAsCss} CSS=${cssValue}`,
        );
      }
    }

    assert.equal(
      fs.readFileSync(DEFAULT_CSS_OUT_PATH, 'utf8'),
      css,
      'committed packages/tokens/dist/tokens.css must match generated output',
    );
    assert.equal(
      fs.readFileSync(DEFAULT_DART_OUT_PATH, 'utf8'),
      dart,
      'committed packages/hugo_ui/lib/src/tokens.g.dart must match generated output',
    );
  } finally {
    fs.rmSync(tmpDir, { recursive: true, force: true });
  }
});

test('UIF-TOKENS AC2: build fails naming the token when missing its high-contrast value', () => {
  const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'hugo-tokens-ac2-'));
  try {
    const baseDoc = JSON.parse(fs.readFileSync(DEFAULT_INPUT_PATH, 'utf8'));

    // Case 1: high-contrast key omitted entirely via CLI invocation
    const missingKeyDoc = structuredClone(baseDoc);
    delete missingKeyDoc.tokens['status.warn'].values['high-contrast'];
    const missingKeyInput = path.join(tmpDir, 'missing-hc.json');
    const cssOut = path.join(tmpDir, 'out', 'tokens.css');
    const dartOut = path.join(tmpDir, 'out', 'tokens.g.dart');
    fs.writeFileSync(missingKeyInput, JSON.stringify(missingKeyDoc, null, 2));

    const res = spawnSync(
      process.execPath,
      [
        buildScriptPath,
        '--input',
        missingKeyInput,
        '--css-out',
        cssOut,
        '--dart-out',
        dartOut,
      ],
      { encoding: 'utf8' },
    );

    assert.notEqual(res.status, 0, 'build must exit non-zero when high-contrast is missing');
    assert.match(res.stderr, /status\.warn/, 'stderr must name the offending token');
    assert.match(res.stderr, /high-contrast/, 'stderr must name the missing theme');
    assert.equal(fs.existsSync(cssOut), false, 'failed build must not write CSS output');
    assert.equal(fs.existsSync(dartOut), false, 'failed build must not write Dart output');

    // Case 2: high-contrast value set to empty string
    const emptyValDoc = structuredClone(baseDoc);
    emptyValDoc.tokens['surface.card'].values['high-contrast'] = '';
    assert.throws(
      () => validateTokens(emptyValDoc),
      (err) =>
        err instanceof Error &&
        err.message.includes('surface.card') &&
        err.message.includes('high-contrast'),
    );
  } finally {
    fs.rmSync(tmpDir, { recursive: true, force: true });
  }
});

test('UIF-TOKENS AC3: clean-checkout build --check, alpha conversion, and determinism', () => {
  const checkStdout = execFileSync(
    process.execPath,
    [buildScriptPath, '--check'],
    { encoding: 'utf8' },
  );
  assert.match(checkStdout, /verified \d+ tokens across 3 themes/);

  assert.equal(REQUIRED_THEMES.length, 3);
  assert.equal(cssHexToDartArgb('#0F1115'), '0xFF0F1115');
  assert.equal(cssHexToDartArgb('#0A0C10CC'), '0xCC0A0C10');

  const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'hugo-tokens-ac3-'));
  try {
    const run1 = buildTokens({
      inputPath: DEFAULT_INPUT_PATH,
      cssOutPath: path.join(tmpDir, 'r1.css'),
      dartOutPath: path.join(tmpDir, 'r1.dart'),
    });
    const run2 = buildTokens({
      inputPath: DEFAULT_INPUT_PATH,
      cssOutPath: path.join(tmpDir, 'r2.css'),
      dartOutPath: path.join(tmpDir, 'r2.dart'),
    });
    assert.equal(run1.css, run2.css);
    assert.equal(run1.dart, run2.dart);
    assert.match(run1.css, /@media \(prefers-reduced-motion: reduce\)/);
    assert.match(run1.css, /@media \(prefers-contrast: more\)/);
  } finally {
    fs.rmSync(tmpDir, { recursive: true, force: true });
  }
});

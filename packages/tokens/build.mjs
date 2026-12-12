#!/usr/bin/env node
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

export const REQUIRED_THEMES = Object.freeze(['dark', 'light', 'high-contrast']);
export const ALLOWED_TYPES = Object.freeze([
  'color',
  'dimension',
  'duration',
  'fontWeight',
  'fontFamily',
]);

const TOKEN_NAME_RE = /^[a-z][a-zA-Z0-9]*\.[a-z][a-zA-Z0-9]*$/;
const HEX_COLOR_RE = /^#(?:[0-9a-fA-F]{6}|[0-9a-fA-F]{8})$/;
const UNSAFE_FONT_RE = /[\r\n\0;{}]/;

const pkgDir = path.dirname(fileURLToPath(import.meta.url));
const repoRoot = path.resolve(pkgDir, '..', '..');

export const DEFAULT_INPUT_PATH = path.join(pkgDir, 'tokens.json');
export const DEFAULT_CSS_OUT_PATH = path.join(pkgDir, 'dist', 'tokens.css');
export const DEFAULT_DART_OUT_PATH = path.join(
  repoRoot,
  'packages',
  'hugo_ui',
  'lib',
  'src',
  'tokens.g.dart',
);

function asciiCompare(a, b) {
  if (a < b) return -1;
  if (a > b) return 1;
  return 0;
}

export function tokenNameToCssVar(tokenName) {
  const [category, key] = tokenName.split('.');
  const kebab = key.replace(/([a-z0-9])([A-Z])/g, '$1-$2').toLowerCase();
  return `--hugo-${category.toLowerCase()}-${kebab}`;
}

export function tokenNameToDartField(tokenName) {
  const [category, key] = tokenName.split('.');
  return `${category}${key[0].toUpperCase()}${key.slice(1)}`;
}

function validateAndNormalizeValue(tokenName, type, theme, rawValue) {
  if (rawValue === undefined || rawValue === null || rawValue === '') {
    throw new Error(
      `Token "${tokenName}" is missing required theme "${theme}" value`,
    );
  }

  switch (type) {
    case 'color': {
      if (typeof rawValue !== 'string' || !HEX_COLOR_RE.test(rawValue)) {
        throw new Error(
          `Token "${tokenName}" (${theme}) has invalid color "${String(rawValue)}" (expected #RRGGBB or #RRGGBBAA)`,
        );
      }
      return rawValue.toUpperCase();
    }
    case 'dimension': {
      if (typeof rawValue !== 'number' || !Number.isFinite(rawValue) || rawValue < 0) {
        throw new Error(
          `Token "${tokenName}" (${theme}) has invalid dimension "${String(rawValue)}" (expected non-negative finite number)`,
        );
      }
      return rawValue;
    }
    case 'duration': {
      if (
        typeof rawValue !== 'number' ||
        !Number.isInteger(rawValue) ||
        rawValue < 0
      ) {
        throw new Error(
          `Token "${tokenName}" (${theme}) has invalid duration "${String(rawValue)}" (expected non-negative integer ms)`,
        );
      }
      return rawValue;
    }
    case 'fontWeight': {
      if (
        typeof rawValue !== 'number' ||
        !Number.isInteger(rawValue) ||
        rawValue < 100 ||
        rawValue > 900 ||
        rawValue % 100 !== 0
      ) {
        throw new Error(
          `Token "${tokenName}" (${theme}) has invalid fontWeight "${String(rawValue)}" (expected 100..900 step 100)`,
        );
      }
      return rawValue;
    }
    case 'fontFamily': {
      if (
        typeof rawValue !== 'string' ||
        rawValue.trim() === '' ||
        UNSAFE_FONT_RE.test(rawValue)
      ) {
        throw new Error(
          `Token "${tokenName}" (${theme}) has invalid fontFamily "${String(rawValue)}"`,
        );
      }
      return rawValue.trim();
    }
    default:
      throw new Error(`Token "${tokenName}" has unsupported type "${String(type)}"`);
  }
}

export function validateTokens(doc) {
  if (doc === null || typeof doc !== 'object' || Array.isArray(doc)) {
    throw new Error('tokens.json root must be a JSON object');
  }
  if (
    doc.tokens === null ||
    typeof doc.tokens !== 'object' ||
    Array.isArray(doc.tokens)
  ) {
    throw new Error('tokens.json must contain a "tokens" object');
  }

  const names = Object.keys(doc.tokens).sort(asciiCompare);
  if (names.length === 0) {
    throw new Error('tokens.json "tokens" object must not be empty');
  }

  const seenCss = new Map();
  const seenDart = new Map();
  const normalized = [];

  for (const name of names) {
    if (!TOKEN_NAME_RE.test(name)) {
      throw new Error(
        `Invalid token name "${name}" (expected "<category>.<camelName>")`,
      );
    }

    const entry = doc.tokens[name];
    if (entry === null || typeof entry !== 'object' || Array.isArray(entry)) {
      throw new Error(`Token "${name}" must be an object`);
    }
    if (!ALLOWED_TYPES.includes(entry.type)) {
      throw new Error(
        `Token "${name}" has invalid type "${String(entry.type)}" (allowed: ${ALLOWED_TYPES.join(', ')})`,
      );
    }
    if (
      entry.values === null ||
      typeof entry.values !== 'object' ||
      Array.isArray(entry.values)
    ) {
      throw new Error(`Token "${name}" is missing a "values" object`);
    }

    const cssVar = tokenNameToCssVar(name);
    if (seenCss.has(cssVar)) {
      throw new Error(
        `Token "${name}" collides with "${seenCss.get(cssVar)}" on CSS variable "${cssVar}"`,
      );
    }
    seenCss.set(cssVar, name);

    const dartField = tokenNameToDartField(name);
    if (seenDart.has(dartField)) {
      throw new Error(
        `Token "${name}" collides with "${seenDart.get(dartField)}" on Dart field "${dartField}"`,
      );
    }
    seenDart.set(dartField, name);

    const values = {};
    for (const theme of REQUIRED_THEMES) {
      if (!Object.prototype.hasOwnProperty.call(entry.values, theme)) {
        throw new Error(
          `Token "${name}" is missing required theme "${theme}" value`,
        );
      }
      values[theme] = validateAndNormalizeValue(
        name,
        entry.type,
        theme,
        entry.values[theme],
      );
    }

    normalized.push({
      name,
      type: entry.type,
      description: typeof entry.description === 'string' ? entry.description : '',
      cssVar,
      dartField,
      values,
    });
  }

  return normalized;
}

function formatCssValue(type, value) {
  switch (type) {
    case 'color':
      return value;
    case 'dimension':
      return `${value}px`;
    case 'duration':
      return `${value}ms`;
    case 'fontWeight':
      return String(value);
    case 'fontFamily':
      return value;
    default:
      throw new Error(`Unsupported token type: ${type}`);
  }
}

function formatDartType(type) {
  switch (type) {
    case 'color':
      return 'Color';
    case 'dimension':
      return 'double';
    case 'duration':
      return 'Duration';
    case 'fontWeight':
      return 'int';
    case 'fontFamily':
      return 'String';
    default:
      throw new Error(`Unsupported token type: ${type}`);
  }
}

export function cssHexToDartArgb(hex) {
  const clean = hex.slice(1).toUpperCase();
  if (clean.length === 6) {
    return `0xFF${clean}`;
  }
  if (clean.length === 8) {
    // CSS #RRGGBBAA -> Flutter Color(0xAARRGGBB)
    return `0x${clean.slice(6, 8)}${clean.slice(0, 6)}`;
  }
  throw new Error(`Invalid hex color: ${hex}`);
}

function escapeDartString(value) {
  return value
    .replace(/\\/g, '\\\\')
    .replace(/'/g, "\\'")
    .replace(/\$/g, '\\$');
}

function formatDartValue(type, value) {
  switch (type) {
    case 'color':
      return `Color(${cssHexToDartArgb(value)})`;
    case 'dimension':
      return Number.isInteger(value) ? `${value}.0` : String(value);
    case 'duration':
      return `Duration(milliseconds: ${value})`;
    case 'fontWeight':
      return String(value);
    case 'fontFamily':
      return `'${escapeDartString(value)}'`;
    default:
      throw new Error(`Unsupported token type: ${type}`);
  }
}

export function renderCss(tokens) {
  const lines = [
    '/* GENERATED CODE - DO NOT MODIFY BY HAND. */',
    '/* Source: packages/tokens/tokens.json */',
    '',
  ];

  const writeDecls = (theme, indent = '  ') => {
    for (const token of tokens) {
      lines.push(`${indent}${token.cssVar}: ${formatCssValue(token.type, token.values[theme])};`);
    }
  };

  lines.push(':root,');
  lines.push('[data-theme="dark"] {');
  lines.push('  color-scheme: dark;');
  writeDecls('dark');
  lines.push('}');
  lines.push('');

  lines.push('[data-theme="light"] {');
  lines.push('  color-scheme: light;');
  writeDecls('light');
  lines.push('}');
  lines.push('');

  lines.push('[data-theme="high-contrast"] {');
  lines.push('  color-scheme: dark;');
  writeDecls('high-contrast');
  lines.push('}');
  lines.push('');

  lines.push('@media (prefers-contrast: more) {');
  lines.push('  :root:not([data-theme]) {');
  lines.push('    color-scheme: dark;');
  writeDecls('high-contrast', '    ');
  lines.push('  }');
  lines.push('}');
  lines.push('');

  const durationTokens = tokens.filter((t) => t.type === 'duration');
  if (durationTokens.length > 0) {
    lines.push('@media (prefers-reduced-motion: reduce) {');
    lines.push('  :root,');
    lines.push('  [data-theme="dark"],');
    lines.push('  [data-theme="light"],');
    lines.push('  [data-theme="high-contrast"] {');
    for (const token of durationTokens) {
      lines.push(`    ${token.cssVar}: 0ms;`);
    }
    lines.push('  }');
    lines.push('}');
    lines.push('');
  }

  return lines.join('\n');
}

export function renderDart(tokens) {
  const lines = [
    '// GENERATED CODE - DO NOT MODIFY BY HAND.',
    '// Source: packages/tokens/tokens.json',
    '',
    "import 'dart:ui' show Color;",
    '',
    '/// Supported visual theme modes for HUGO clients.',
    'enum HugoThemeMode { dark, light, highContrast }',
    '',
    '/// Immutable set of resolved HUGO design tokens for one theme.',
    'final class HugoTokenSet {',
    '  const HugoTokenSet({',
  ];

  for (const token of tokens) {
    lines.push(`    required this.${token.dartField},`);
  }
  lines.push('  });');
  lines.push('');

  for (const token of tokens) {
    lines.push(`  final ${formatDartType(token.type)} ${token.dartField};`);
  }
  lines.push('}');
  lines.push('');

  lines.push('/// Generated HUGO design tokens across dark, light, and high-contrast themes.');
  lines.push('abstract final class HugoTokens {');

  const themePairs = [
    ['dark', 'dark'],
    ['light', 'light'],
    ['highContrast', 'high-contrast'],
  ];

  for (const [dartName, themeKey] of themePairs) {
    lines.push(`  static const HugoTokenSet ${dartName} = HugoTokenSet(`);
    for (const token of tokens) {
      lines.push(
        `    ${token.dartField}: ${formatDartValue(token.type, token.values[themeKey])},`,
      );
    }
    lines.push('  );');
    lines.push('');
  }

  lines.push('  static HugoTokenSet of(HugoThemeMode mode) {');
  lines.push('    switch (mode) {');
  lines.push('      case HugoThemeMode.dark:');
  lines.push('        return dark;');
  lines.push('      case HugoThemeMode.light:');
  lines.push('        return light;');
  lines.push('      case HugoThemeMode.highContrast:');
  lines.push('        return highContrast;');
  lines.push('    }');
  lines.push('  }');
  lines.push('}');
  lines.push('');

  return lines.join('\n');
}

export function buildTokens({
  inputPath = DEFAULT_INPUT_PATH,
  cssOutPath = DEFAULT_CSS_OUT_PATH,
  dartOutPath = DEFAULT_DART_OUT_PATH,
  check = false,
} = {}) {
  const raw = fs.readFileSync(inputPath, 'utf8');
  let doc;
  try {
    doc = JSON.parse(raw);
  } catch (err) {
    throw new Error(`Failed to parse ${inputPath}: ${err.message}`);
  }

  const tokens = validateTokens(doc);
  const css = renderCss(tokens);
  const dart = renderDart(tokens);

  if (check) {
    const drifted = [];
    for (const [filePath, expected] of [
      [cssOutPath, css],
      [dartOutPath, dart],
    ]) {
      if (!fs.existsSync(filePath)) {
        drifted.push(`${filePath} (missing)`);
        continue;
      }
      const actual = fs.readFileSync(filePath, 'utf8');
      if (actual !== expected) {
        drifted.push(`${filePath} (out of date)`);
      }
    }
    if (drifted.length > 0) {
      throw new Error(
        `Generated token files are out of sync with ${inputPath}: ${drifted.join(', ')}. Run "node packages/tokens/build.mjs".`,
      );
    }
    return { tokens, css, dart };
  }

  fs.mkdirSync(path.dirname(cssOutPath), { recursive: true });
  fs.mkdirSync(path.dirname(dartOutPath), { recursive: true });
  fs.writeFileSync(cssOutPath, css, 'utf8');
  fs.writeFileSync(dartOutPath, dart, 'utf8');

  return { tokens, css, dart };
}

function parseCliArgs(argv) {
  const opts = {
    inputPath: DEFAULT_INPUT_PATH,
    cssOutPath: DEFAULT_CSS_OUT_PATH,
    dartOutPath: DEFAULT_DART_OUT_PATH,
    check: false,
  };

  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i];
    if (arg === '--check') {
      opts.check = true;
    } else if (arg === '--input' && i + 1 < argv.length) {
      opts.inputPath = path.resolve(process.cwd(), argv[++i]);
    } else if (arg === '--css-out' && i + 1 < argv.length) {
      opts.cssOutPath = path.resolve(process.cwd(), argv[++i]);
    } else if (arg === '--dart-out' && i + 1 < argv.length) {
      opts.dartOutPath = path.resolve(process.cwd(), argv[++i]);
    } else {
      throw new Error(`Unknown or incomplete argument: ${arg}`);
    }
  }
  return opts;
}

const isMain =
  process.argv[1] !== undefined &&
  path.resolve(process.argv[1]) === fileURLToPath(import.meta.url);

if (isMain) {
  try {
    const opts = parseCliArgs(process.argv.slice(2));
    const { tokens } = buildTokens(opts);
    const mode = opts.check ? 'verified' : 'generated';
    process.stdout.write(
      `tokens: ${mode} ${tokens.length} tokens across ${REQUIRED_THEMES.length} themes\n`,
    );
  } catch (err) {
    process.stderr.write(`tokens build error: ${err.message}\n`);
    process.exit(1);
  }
}

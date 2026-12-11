import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';

import { resolveRef } from './redocly-plugin.mjs';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const REPO_ROOT = path.resolve(__dirname, '..', '..');
const REDOCLY_CONFIG = path.join(REPO_ROOT, 'api', 'openapi', '.redocly.yaml');

function runRedoclyLint(args) {
  try {
    const out = execFileSync('redocly', ['lint', ...args], {
      cwd: REPO_ROOT,
      encoding: 'utf8',
      stdio: ['ignore', 'pipe', 'pipe'],
    });
    return { ok: true, output: out };
  } catch (err) {
    return {
      ok: false,
      status: err.status,
      output: `${err.stdout || ''}\n${err.stderr || ''}`,
    };
  }
}

test('resolveRef preserves source document URI across chained cross-file $refs', () => {
  const docs = {
    '/repo/api/openapi/paths/widgets.yaml': {
      opRef: { $ref: '../hugo.v1.yaml#/components/responses/WidgetResp' },
    },
    '/repo/api/openapi/hugo.v1.yaml': {
      '#/components/responses/WidgetResp': {
        description: 'OK',
        content: {
          'application/json': {
            schema: { $ref: '#/components/schemas/WidgetListAlias' },
          },
        },
      },
      '#/components/schemas/WidgetListAlias': {
        $ref: './schemas/widget.yaml#/WidgetList',
      },
    },
    '/repo/api/openapi/schemas/widget.yaml': {
      '#/WidgetList': {
        type: 'object',
        example: { items: [{ id: 'w_1' }] },
      },
    },
  };

  const calls = [];
  const ctx = {
    resolve(refObj, from = '/repo/api/openapi/paths/widgets.yaml') {
      calls.push({ ref: refObj.$ref, from });
      const [filePart, pointerPart] = refObj.$ref.split('#');
      const targetFile = filePart ? path.resolve(path.dirname(from), filePart) : from;
      const pointer = `#${pointerPart || ''}`;
      const node = docs[targetFile]?.[pointer];
      if (node === undefined) {
        return { node: undefined };
      }
      return {
        node,
        location: { source: { absoluteRef: targetFile } },
      };
    },
  };

  // Hop 1: Operation response in paths/widgets.yaml -> ../hugo.v1.yaml#/components/responses/WidgetResp
  const resp = resolveRef(docs['/repo/api/openapi/paths/widgets.yaml'].opRef, ctx);
  assert.equal(resp.from, '/repo/api/openapi/hugo.v1.yaml');
  assert.equal(resp.node.description, 'OK');

  // Hop 2 & 3: Local #/components/schemas/WidgetListAlias inside hugo.v1.yaml -> ./schemas/widget.yaml#/WidgetList
  const schema = resolveRef(resp.node.content['application/json'].schema, ctx, resp.from);
  assert.equal(schema.from, '/repo/api/openapi/schemas/widget.yaml');
  assert.deepEqual(schema.node.example, { items: [{ id: 'w_1' }] });
  assert.deepEqual(calls, [
    {
      ref: '../hugo.v1.yaml#/components/responses/WidgetResp',
      from: '/repo/api/openapi/paths/widgets.yaml',
    },
    {
      ref: '#/components/schemas/WidgetListAlias',
      from: '/repo/api/openapi/hugo.v1.yaml',
    },
    {
      ref: './schemas/widget.yaml#/WidgetList',
      from: '/repo/api/openapi/hugo.v1.yaml',
    },
  ]);
});

test('resolveRef terminates safely on cyclic $ref chains', () => {
  let hops = 0;
  const ctx = {
    location: { source: { absoluteRef: '/doc.yaml' } },
    resolve(refObj, from = '/doc.yaml') {
      hops++;
      if (refObj.$ref === '#/a') {
        return { node: { $ref: '#/b' }, location: { source: { absoluteRef: from } } };
      }
      return { node: { $ref: '#/a' }, location: { source: { absoluteRef: from } } };
    },
  };
  const out = resolveRef({ $ref: '#/a' }, ctx);
  assert.equal(out.node.$ref, '#/a');
  assert.equal(hops, 2);
});

test('redocly lint resolves schema-level examples across chained cross-file $refs', () => {
  const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'hugo-redocly-xref-'));
  try {
    fs.mkdirSync(path.join(tmpDir, 'paths'), { recursive: true });
    fs.mkdirSync(path.join(tmpDir, 'schemas'), { recursive: true });

    const writeFixture = (schemaWithExample) => {
      fs.writeFileSync(
        path.join(tmpDir, 'schemas', 'widget.yaml'),
        schemaWithExample
          ? `WidgetList:\n  type: object\n  properties:\n    items:\n      type: array\n      items:\n        type: string\n  example:\n    items: ["alpha"]\n`
          : `WidgetList:\n  type: object\n  properties:\n    items:\n      type: array\n      items:\n        type: string\n`,
      );

      fs.writeFileSync(
        path.join(tmpDir, 'paths', 'widgets.yaml'),
        `/api/v1/widgets:\n  get:\n    operationId: listWidgets\n    summary: List widgets\n    x-audience: external\n    x-status: planned\n    x-ticket: API-WIDGETS\n    security:\n      - session: []\n    x-authz:\n      obj: bot\n      act: read\n    responses:\n      '200':\n        $ref: ../root.yaml#/components/responses/WidgetListResponse\n      '400':\n        description: Bad request\n      '500':\n        description: Internal error\n`,
      );

      fs.writeFileSync(
        path.join(tmpDir, 'root.yaml'),
        `openapi: 3.1.0\ninfo:\n  title: Cross-file Ref Fixture\n  version: v1\nservers:\n  - url: https://hugo.localtest.me\ncomponents:\n  securitySchemes:\n    session:\n      type: http\n      scheme: bearer\n  responses:\n    WidgetListResponse:\n      description: OK\n      content:\n        application/json:\n          schema:\n            $ref: '#/components/schemas/WidgetListAlias'\n  schemas:\n    WidgetListAlias:\n      $ref: './schemas/widget.yaml#/WidgetList'\npaths:\n  /api/v1/widgets:\n    $ref: './paths/widgets.yaml#/~1api~1v1~1widgets'\n`,
      );
    };

    // Positive: chained cross-file $ref (paths/widgets.yaml -> root.yaml response -> root.yaml schema -> schemas/widget.yaml) finds example.
    writeFixture(true);
    const passRes = runRedoclyLint(['--config', REDOCLY_CONFIG, path.join(tmpDir, 'root.yaml')]);
    assert.equal(passRes.ok, true, `expected chained cross-file $ref with schema example to pass:\n${passRes.output}`);

    // Negative: removing example from schemas/widget.yaml fails hugo/require-operation-example.
    writeFixture(false);
    const failRes = runRedoclyLint(['--config', REDOCLY_CONFIG, path.join(tmpDir, 'root.yaml')]);
    assert.equal(failRes.ok, false, 'expected chained cross-file $ref without any example to fail');
    assert.match(failRes.output, /listWidgets/);
    assert.match(failRes.output, /example/);
  } finally {
    fs.rmSync(tmpDir, { recursive: true, force: true });
  }
});

test('redocly lint rejects invalid x-status on internal API documents even when require-planned-ticket is off', () => {
  const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'hugo-redocly-internal-'));
  try {
    const internalSpec = path.join(tmpDir, 'internal.yaml');
    const cfgPath = path.join(tmpDir, '.redocly.yaml');
    const relPlugin = path.relative(tmpDir, path.join(REPO_ROOT, 'scripts', 'openapi', 'redocly-plugin.mjs'));

    fs.writeFileSync(
      cfgPath,
      `extends:\n  - minimal\nplugins:\n  - ${relPlugin}\napis:\n  internal:\n    root: ./internal.yaml\n    rules:\n      no-empty-servers: off\n      hugo/require-planned-ticket: off\nrules:\n  struct: error\n  hugo/require-operation-id: error\n  hugo/require-x-audience: error\n  hugo/require-security-and-authz: error\n  hugo/require-error-responses: error\n  hugo/require-operation-example: error\n  hugo/valid-x-status: error\n  hugo/require-planned-ticket: error\n`,
    );

    fs.writeFileSync(
      internalSpec,
      `openapi: 3.1.0\ninfo:\n  title: Internal Test\n  version: v1\npaths:\n  /healthz:\n    get:\n      operationId: getHealthz\n      summary: Liveness\n      x-audience: internal\n      x-status: bogus-status\n      security: []\n      x-public-reason: liveness check\n      responses:\n        '200':\n          description: OK\n          content:\n            application/json:\n              schema:\n                type: object\n              example: {}\n        '500':\n          description: Internal error\n`,
    );

    const res = runRedoclyLint(['--config', cfgPath]);
    assert.equal(res.ok, false, 'expected invalid x-status in internal API to fail hugo/valid-x-status');
    assert.match(res.output, /getHealthz/);
    assert.match(res.output, /x-status/);
    assert.match(res.output, /bogus-status/);
  } finally {
    fs.rmSync(tmpDir, { recursive: true, force: true });
  }
});

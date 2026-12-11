import assert from 'node:assert/strict';
import test from 'node:test';

import {
  EVENT_TYPES,
  UnknownEventError,
  isEventType,
  matchHugoEvent,
  parseHugoEvent,
} from '../dist/index.js';

const baseEnvelope = {
  account_id: '01J000000000000000000000AA',
  device_id: '01J000000000000000000000BB',
  seq: 1,
  fence: 4,
  at: '2026-12-10T15:00:00Z',
  bot_id: '01J000000000000000000000CC',
};

test('EVENT_TYPES exposes all 40 sorted AsyncAPI event types', () => {
  assert.equal(EVENT_TYPES.length, 40);
  const sorted = [...EVENT_TYPES].sort();
  assert.deepEqual([...EVENT_TYPES], sorted);
  for (const t of EVENT_TYPES) {
    assert.equal(isEventType(t), true, `expected isEventType(${t}) === true`);
  }
  assert.equal(isEventType('unknown.event'), false);
  assert.equal(isEventType(''), false);
});

test('parseHugoEvent and matchHugoEvent dispatch every registered event type exhaustively', () => {
  const handlers = Object.fromEntries(
    EVENT_TYPES.map((t) => [t, (ev) => `${ev.type}:${ev.seq}`]),
  );

  for (let i = 0; i < EVENT_TYPES.length; i += 1) {
    const type = EVENT_TYPES[i];
    const parsed = parseHugoEvent({
      ...baseEnvelope,
      seq: i + 1,
      type,
      data: { sample: true },
    });
    assert.equal(parsed.type, type);
    assert.equal(matchHugoEvent(parsed, handlers), `${type}:${i + 1}`);
  }
});

test('parseHugoEvent throws UnknownEventError for unregistered event types', () => {
  for (const badType of ['bogus.unknown', '', 'MESSAGE.CREATED', 'run.unknown']) {
    assert.throws(
      () =>
        parseHugoEvent({
          ...baseEnvelope,
          type: badType,
          data: {},
        }),
      (err) => err instanceof UnknownEventError && err.eventType === badType,
    );
  }
});

test('parseHugoEvent rejects malformed envelopes', () => {
  assert.throws(() => parseHugoEvent(null), TypeError);
  assert.throws(() => parseHugoEvent([]), TypeError);
  assert.throws(
    () =>
      parseHugoEvent({
        ...baseEnvelope,
        type: 'bot.presence',
        data: null,
      }),
    TypeError,
  );
});

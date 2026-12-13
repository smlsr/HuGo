import { describe, expect, it } from 'vitest';
import { FIRE_ID_RE, ULID_RE } from '../../lib/ids';
import { COLLAB_IDS } from '../collabIds';

describe('COLLAB_IDS fixture guard (R2-10 & R2-16)', () => {
  it('matches ULID_RE for every ULID fixture and FIRE_ID_RE for routine fire IDs', () => {
    for (const [key, value] of Object.entries(COLLAB_IDS)) {
      if (key === 'fireWithRun' || key === 'fireWithoutRun') {
        expect(value, `COLLAB_IDS.${key}`).toMatch(FIRE_ID_RE);
      } else {
        expect(value, `COLLAB_IDS.${key}`).toMatch(ULID_RE);
      }
    }
  });
});

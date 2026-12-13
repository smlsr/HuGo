import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_app/data/repos/collab_repositories.dart';

import 'collab_ids.dart';

void main() {
  final fireIdRe = RegExp(r'^[0-9a-f]{32}$');

  test('CollabIds fixtures match ULID / 32-hex fire_id rules (R2-10 & R2-16)', () {
    const ulidFixtures = <String, String>{
      'accountAcme': CollabIds.accountAcme,
      'ownerUser': CollabIds.ownerUser,
      'botAtlas': CollabIds.botAtlas,
      'botScout': CollabIds.botScout,
      'boardAccountAll': CollabIds.boardAccountAll,
      'boardGoAgents': CollabIds.boardGoAgents,
      'topic1': CollabIds.topic1,
      'conversation1': CollabIds.conversation1,
      'dm1': CollabIds.dm1,
      'routine1': CollabIds.routine1,
      'run2': CollabIds.run2,
      'device1': CollabIds.device1,
      'peerRequest1': CollabIds.peerRequest1,
      'grant1': CollabIds.grant1,
      'transfer1': CollabIds.transfer1,
      'attachment1': CollabIds.attachment1,
      'attachment2': CollabIds.attachment2,
      'post1': CollabIds.post1,
      'post2': CollabIds.post2,
      'event1': CollabIds.event1,
      'eventProjected': CollabIds.eventProjected,
      'eventMcp': CollabIds.eventMcp,
    };

    for (final entry in ulidFixtures.entries) {
      expect(
        kUlidRegExp.hasMatch(entry.value),
        isTrue,
        reason: 'CollabIds.${entry.key} (${entry.value}) must be a valid ULID',
      );
    }

    expect(fireIdRe.hasMatch(CollabIds.fireWithRun), isTrue);
    expect(fireIdRe.hasMatch(CollabIds.fireWithoutRun), isTrue);
  });
}

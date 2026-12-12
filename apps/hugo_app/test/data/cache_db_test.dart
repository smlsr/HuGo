// Ticket: UIF-FL-DATA
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/data/cache/db.dart';

void main() {
  late HugoCacheDb db;

  setUp(() {
    db = HugoCacheDb.inMemory();
  });

  tearDown(() async {
    await db.close();
  });

  test('caches bots, conversations, messages, and approvals with lossless round-trip', () async {
    final now = DateTime.utc(2026, 12, 12, 12, 0, 0);

    await db.upsertBots(
      <Bot>[
        Bot(
          id: 'bot_atlas',
          name: 'Atlas',
          placement: 'cloud',
          approvalMode: 'confirm',
          memoryOn: true,
          version: 3,
          createdAt: now,
        ),
      ],
      accountId: 'acct_acme',
      cachedAt: now,
    );

    await db.updateBotPresence(
      botId: 'bot_atlas',
      accountId: 'acct_acme',
      online: true,
      state: 'idle',
      at: now,
    );

    final botRow = await db.getBotRow('bot_atlas', accountId: 'acct_acme');
    expect(botRow?.online, isTrue);
    expect(botRow?.presenceState, 'idle');

    // Batch refresh must preserve live presence metadata on existing bots.
    await db.upsertBots(
      <Bot>[
        Bot(
          id: 'bot_atlas',
          name: 'Atlas',
          placement: 'cloud',
          approvalMode: 'confirm',
          memoryOn: true,
          version: 4,
          createdAt: now,
        ),
      ],
      accountId: 'acct_acme',
      cachedAt: now,
    );
    final refreshedRow = await db.getBotRow('bot_atlas', accountId: 'acct_acme');
    expect(refreshedRow?.online, isTrue);
    expect(refreshedRow?.presenceState, 'idle');
    expect(refreshedRow?.version, 4);

    final bots = await db.listBots(accountId: 'acct_acme');
    expect(bots, hasLength(1));
    expect(bots.first.name, 'Atlas');
    expect(bots.first.approvalMode, 'confirm');

    await db.upsertConversation(
      Conversation(
        id: 'conv_1',
        botId: 'bot_atlas',
        kind: 'dm',
        title: 'Launch checklist',
        createdAt: now,
      ),
      accountId: 'acct_acme',
      cachedAt: now,
    );

    final convs = await db.listConversations(
      accountId: 'acct_acme',
      botId: 'bot_atlas',
    );
    expect(convs, hasLength(1));
    expect(convs.first.title, 'Launch checklist');

    // Insert messages out of chronological order and verify sorted retrieval.
    await db.upsertMessage(
      id: 'msg_2',
      accountId: 'acct_acme',
      conversationId: 'conv_1',
      role: 'assistant',
      blocks: const <EventMessageBlock>[
        EventMessageBlock(kind: 'text', text: 'Second reply'),
      ],
      seq: 2,
      createdAt: now.add(const Duration(seconds: 5)),
    );
    await db.upsertMessage(
      id: 'msg_1',
      accountId: 'acct_acme',
      conversationId: 'conv_1',
      role: 'user',
      blocks: const <EventMessageBlock>[
        EventMessageBlock(kind: 'text', text: 'First prompt'),
      ],
      seq: 1,
      createdAt: now,
    );

    final messages = await db.listMessages(
      accountId: 'acct_acme',
      conversationId: 'conv_1',
    );
    expect(messages.map((m) => m.id).toList(), <String>['msg_1', 'msg_2']);
    expect(
      HugoCacheDb.decodeMessageBlocks(messages.first.blocksJson).first.text,
      'First prompt',
    );

    await db.upsertApproval(
      Approval(
        id: 'apr_1',
        runId: 'run_1',
        toolCallId: 'tc_1',
        kind: 'shell',
        summary: 'Run deploy script',
        status: 'pending',
        createdAt: now,
      ),
      accountId: 'acct_acme',
      cachedAt: now,
    );

    final approvals = await db.listApprovals(
      accountId: 'acct_acme',
      status: 'pending',
    );
    expect(approvals, hasLength(1));
    expect(approvals.first.summary, 'Run deploy script');
  });

  test('isolates cached data strictly across tenants and clears only target account', () async {
    final now = DateTime.utc(2026, 12, 12, 12, 0, 0);

    await db.upsertBot(
      Bot(id: 'bot_shared_id', name: 'Acme Bot'),
      accountId: 'acct_acme',
      cachedAt: now,
    );
    await db.upsertBot(
      Bot(id: 'bot_shared_id', name: 'Globex Bot'),
      accountId: 'acct_globex',
      cachedAt: now,
    );

    expect(
      (await db.listBots(accountId: 'acct_acme')).map((b) => b.name),
      <String>['Acme Bot'],
    );
    expect(
      (await db.listBots(accountId: 'acct_globex')).map((b) => b.name),
      <String>['Globex Bot'],
    );

    await db.clearAccount('acct_acme');

    expect(await db.listBots(accountId: 'acct_acme'), isEmpty);
    expect(
      (await db.listBots(accountId: 'acct_globex')).map((b) => b.name),
      <String>['Globex Bot'],
    );
  });

  test('advances event cursors monotonically and ignores lower seq replays', () async {
    final first = await db.advanceCursor(
      streamKey: 'conversation:conv_1',
      accountId: 'acct_acme',
      deviceId: 'dev_1',
      seq: 5,
      fence: 1,
    );
    expect(first, isTrue);

    final regression = await db.advanceCursor(
      streamKey: 'conversation:conv_1',
      accountId: 'acct_acme',
      deviceId: 'dev_1',
      seq: 3,
      fence: 1,
    );
    expect(regression, isFalse);

    final row = await db.getCursor(
      streamKey: 'conversation:conv_1',
      deviceId: 'dev_1',
    );
    expect(row?.lastSeq, 5);
    expect(await db.getMaxSeqForStream('conversation:conv_1'), 5);
  });
}

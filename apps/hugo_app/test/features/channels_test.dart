import 'dart:async';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/logging.dart';
import 'package:hugo_app/data/repos/repo_result.dart';
import 'package:hugo_app/features/channels/controller.dart';
import 'package:hugo_app/features/channels/screen.dart';
import 'package:hugo_chat/hugo_chat.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

class _FakeChannelsGateway implements ChannelsGateway {
  _FakeChannelsGateway({
    Channel? channel,
    List<Bot>? bots,
    List<HugoChatMessage>? messages,
    this.failLoad = false,
    this.loadOffline = false,
    this.loadCompleter,
  })  : channel = channel ??
            Channel(
              id: 'ch_ops',
              name: '#ops-warroom',
              instructions: 'Coordinate customer escalations.',
              routing: 'auto',
              version: 1,
              conversationId: 'conv_ops',
              members: <ChannelMember>[
                ChannelMember(
                  memberKind: ChannelMemberMemberKindEnum.bot,
                  memberId: 'bot_atlas',
                ),
                ChannelMember(
                  memberKind: ChannelMemberMemberKindEnum.bot,
                  memberId: 'bot_scout',
                ),
              ],
            ),
        bots = bots ??
            <Bot>[
              Bot(id: 'bot_atlas', name: 'atlas'),
              Bot(id: 'bot_scout', name: 'scout'),
              Bot(id: 'bot_scribe', name: 'scribe'),
            ],
        messages = List<HugoChatMessage>.from(messages ?? const <HugoChatMessage>[]);

  Channel channel;
  final List<Bot> bots;
  final List<HugoChatMessage> messages;
  bool failLoad;
  bool loadOffline;
  Completer<void>? loadCompleter;

  int sendCalls = 0;
  int membersCalls = 0;
  int routingCalls = 0;
  Map<String, Object?>? lastSendBody;
  Map<String, Object?>? lastUpdateBody;
  Map<String, Object?>? lastMembersBody;
  bool failSend = false;

  @override
  Future<Channel> getChannel(String channelId) async {
    if (loadCompleter != null && !loadCompleter!.isCompleted) {
      await loadCompleter!.future;
    }
    if (loadOffline) {
      throw const HugoApiException(
        message: 'Network unreachable',
        isOffline: true,
      );
    }
    if (failLoad) {
      throw const HugoApiException(
        message: 'Channel service unavailable',
        statusCode: 500,
      );
    }
    return channel;
  }

  @override
  Future<List<Bot>> listBots() async => List<Bot>.unmodifiable(bots);

  @override
  Future<Channel> updateChannel(
    String channelId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) async {
    routingCalls++;
    lastUpdateBody = body;
    channel = channel.copyWith(
      routing: (body['routing'] as String?) ?? channel.routing,
      leadBotId: body['lead_bot_id'] as String?,
      version: (channel.version ?? 1) + 1,
    );
    return channel;
  }

  @override
  Future<Channel> putChannelMembers(
    String channelId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) async {
    membersCalls++;
    lastMembersBody = Map<String, Object?>.from(body);
    final raw = (body['members'] as List<dynamic>? ?? const <dynamic>[])
        .whereType<Map>()
        .map(
          (m) => ChannelMember(
            memberKind: m['member_kind'] == 'user'
                ? ChannelMemberMemberKindEnum.user
                : ChannelMemberMemberKindEnum.bot,
            memberId: m['member_id'].toString(),
          ),
        )
        .toList(growable: false);
    channel = channel.copyWith(
      members: raw,
      leadBotId: (body['lead_bot_id'] as String?) ?? channel.leadBotId,
      version: (channel.version ?? 1) + 1,
    );
    return channel;
  }

  @override
  Future<Channel> sendChannelMessage(
    String channelId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) async {
    sendCalls++;
    lastSendBody = body;
    if (failSend) {
      throw const HugoApiException(
        message: 'Channel send rejected',
        statusCode: 500,
      );
    }
    return channel.copyWith(
      queued: false,
      messageId: 'msg_ch_$sendCalls',
      runId: 'run_ch_$sendCalls',
    );
  }

  @override
  Future<List<HugoChatMessage>> listConversationMessages(
    String conversationId,
  ) async {
    return List<HugoChatMessage>.unmodifiable(messages);
  }
}

class _FixedConnectivityController extends ConnectivityStatusController {
  _FixedConnectivityController(this.initial);
  final ConnectivityStatus initial;
  @override
  ConnectivityStatus build() => initial;
}

Widget _wrapChannel({
  required _FakeChannelsGateway gateway,
  String channelId = 'ch_ops',
  ShellPermissions? permissions,
  MemoryHugoShellLogger? logger,
  ConnectivityStatus connectivity = ConnectivityStatus.online,
}) {
  final effectivePerms = permissions ??
      ShellPermissions.fromPairs(const <PermissionRequirement>[
        PermissionRequirement('channel', 'read'),
        PermissionRequirement('channel', 'write'),
      ]);
  return ProviderScope(
    key: UniqueKey(),
    overrides: [
      channelsGatewayProvider.overrideWithValue(gateway),
      shellPermissionsProvider.overrideWith((ref) async => effectivePerms),
      connectivityStatusProvider.overrideWith(
        () => _FixedConnectivityController(connectivity),
      ),
      if (logger != null) hugoShellLoggerProvider.overrideWithValue(logger),
    ],
    child: MaterialApp(
      theme: HugoTheme.build(mode: HugoThemeMode.light),
      home: Scaffold(
        body: SizedBox(
          width: 1280,
          height: 960,
          child: ChannelScreen(channelId: channelId),
        ),
      ),
    ),
  );
}

void main() {
  group('FL-CHANNELS (S19)', () {
    testWidgets(
      'FL-CHANNELS AC1: sends @bot mentioned message, renders transcript and routed bot reply',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        final logger = MemoryHugoShellLogger();
        final gateway = _FakeChannelsGateway();

        await tester.pumpWidget(_wrapChannel(gateway: gateway, logger: logger));
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('channel-page')), findsOneWidget);

        await tester.tap(find.byKey(const Key('channel-mention-bot_atlas')));
        await tester.pumpAndSettle();
        await tester.enterText(
          find.byKey(const Key('channel-message-input')),
          '@atlas check open incidents',
        );
        await tester.tap(find.byKey(const Key('channel-send')));
        await tester.pumpAndSettle();

        expect(gateway.sendCalls, 1);
        expect(gateway.lastSendBody?['mentions'], <String>['bot_atlas']);
        expect(find.text('@atlas check open incidents'), findsOneWidget);
        expect(find.textContaining('Routed to atlas'), findsOneWidget);
        expect(logger.records.any((r) => r.event == kChannelsLogEvent), isTrue);
      },
    );

    testWidgets(
      'FL-CHANNELS AC2: enforces 2..6 bot member limit and switches routing mode between auto and lead',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        final gateway = _FakeChannelsGateway();
        await tester.pumpWidget(_wrapChannel(gateway: gateway));
        await tester.pumpAndSettle();

        await tester.tap(find.byKey(const Key('channel-member-bot-bot_scout')));
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const Key('channel-members-save')));
        await tester.pumpAndSettle();
        expect(gateway.membersCalls, 0);
        expect(
          find.textContaining('between 2 and 6 bot members'),
          findsOneWidget,
        );

        await tester.tap(find.byKey(const Key('channel-member-bot-bot_scout')));
        await tester.tap(find.byKey(const Key('channel-member-bot-bot_scribe')));
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const Key('channel-members-save')));
        await tester.pumpAndSettle();
        expect(gateway.membersCalls, 1);
        expect(find.text('3 bots'), findsOneWidget);

        await tester.tap(find.byKey(const Key('channel-routing-pick')));
        await tester.pumpAndSettle();
        expect(gateway.routingCalls, 1);
        expect(gateway.lastUpdateBody?['routing'], 'lead');
        expect(find.textContaining('Routing: Lead'), findsOneWidget);
      },
    );

    testWidgets(
      'FL-CHANNELS AC3: renders all 5 UX states and enforces channel:write Casbin gating',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        final gate = Completer<void>();
        await tester.pumpWidget(
          _wrapChannel(gateway: _FakeChannelsGateway(loadCompleter: gate)),
        );
        await tester.pump();
        expect(find.byKey(const Key('screen-state-loading')), findsOneWidget);
        gate.complete();
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);

        await tester.pumpWidget(
          _wrapChannel(
            gateway: _FakeChannelsGateway(
              channel: Channel(id: '', members: const <ChannelMember>[]),
            ),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-empty')), findsOneWidget);

        await tester.pumpWidget(
          _wrapChannel(gateway: _FakeChannelsGateway(failLoad: true)),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-error')), findsOneWidget);

        await tester.pumpWidget(
          _wrapChannel(
            gateway: _FakeChannelsGateway(loadOffline: true),
            connectivity: ConnectivityStatus.offline,
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);
        expect(find.byKey(const Key('offline-banner')), findsOneWidget);
      },
    );

    testWidgets(
      'FL-CHANNELS AC4: viewer@acme.test with channel:read hides composer and settings actions',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        await tester.pumpWidget(
          _wrapChannel(
            gateway: _FakeChannelsGateway(),
            permissions: ShellPermissions.fromPairs(
              const <PermissionRequirement>[
                PermissionRequirement('channel', 'read'),
              ],
            ),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('channel-page')), findsOneWidget);
        expect(find.byKey(const Key('channel-send')), findsNothing);
        expect(find.byKey(const Key('channel-members-save')), findsNothing);
        expect(find.byKey(const Key('channel-routing-pick')), findsNothing);
      },
    );

    testWidgets(
      'FL-CHANNELS AC5: owner@acme.test verifies channel-send, channel-members-save, and channel-routing-pick',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        final gw = _FakeChannelsGateway();
        await tester.pumpWidget(_wrapChannel(gateway: gw));
        await tester.pumpAndSettle();

        await tester.enterText(
          find.byKey(const Key('channel-message-input')),
          '@atlas check deploy',
        );
        await tester.tap(find.byKey(const Key('channel-send')));
        await tester.pumpAndSettle();
        expect(find.textContaining('Routed to atlas'), findsOneWidget);

        await tester.ensureVisible(
          find.byKey(const Key('channel-member-bot-bot_scribe')),
        );
        await tester.tap(find.byKey(const Key('channel-member-bot-bot_scribe')));
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const Key('channel-members-save')));
        await tester.pumpAndSettle();
        expect(
          gw.channel.members?.map((m) => m.memberId),
          contains('bot_scribe'),
        );

        await tester.tap(find.byKey(const Key('channel-routing-pick')));
        await tester.pumpAndSettle();
        expect(find.textContaining('Routing: Lead'), findsOneWidget);
      },
    );

    testWidgets(
      'FL-CHANNELS AC6: displays explicit text routing mode pill and member count',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        await tester.pumpWidget(_wrapChannel(gateway: _FakeChannelsGateway()));
        await tester.pumpAndSettle();
        expect(find.text('Routing: Auto'), findsOneWidget);
        expect(find.text('2 bots'), findsOneWidget);
      },
    );

    testWidgets(
      'FL-CHANNELS R1 regressions (#11-#12): putChannelMembers sends version and valid lead_bot_id, lead picker hides unsaved bots, and failed send preserves composer text',
      (WidgetTester tester) async {
        await tester.binding.setSurfaceSize(const Size(1280, 960));
        addTearDown(() => tester.binding.setSurfaceSize(null));

        final gw = _FakeChannelsGateway(
          channel: Channel(
            id: 'ch_ops',
            name: '#ops-warroom',
            routing: 'lead',
            leadBotId: 'bot_atlas',
            version: 7,
            conversationId: 'conv_ops',
            members: <ChannelMember>[
              ChannelMember(
                memberKind: ChannelMemberMemberKindEnum.bot,
                memberId: 'bot_atlas',
              ),
              ChannelMember(
                memberKind: ChannelMemberMemberKindEnum.bot,
                memberId: 'bot_scout',
              ),
            ],
          ),
        )..failSend = true;

        await tester.pumpWidget(_wrapChannel(gateway: gw));
        await tester.pumpAndSettle();

        // #12: failed send must preserve composer text.
        await tester.enterText(
          find.byKey(const Key('channel-message-input')),
          'Keep this draft on error',
        );
        await tester.tap(find.byKey(const Key('channel-send')));
        await tester.pumpAndSettle();
        expect(find.text('Keep this draft on error'), findsOneWidget);

        // #11: toggling unsaved bot_scribe does NOT expose it as lead until saved.
        await tester.ensureVisible(
          find.byKey(const Key('channel-member-bot-bot_scribe')),
        );
        await tester.tap(find.byKey(const Key('channel-member-bot-bot_scribe')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('channel-lead-bot-bot_scribe')), findsNothing);

        // Removing current lead (bot_atlas) and saving sends version + replacement lead_bot_id.
        await tester.ensureVisible(
          find.byKey(const Key('channel-member-bot-bot_atlas')),
        );
        await tester.tap(find.byKey(const Key('channel-member-bot-bot_atlas')));
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const Key('channel-members-save')));
        await tester.pumpAndSettle();

        expect(gw.lastMembersBody?['version'], 7);
        expect(gw.lastMembersBody?['lead_bot_id'], 'bot_scout');
      },
    );
  });
}

// Ticket: FL-ROSTER
import 'dart:async';
import 'dart:io';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/screen_state.dart';
import 'package:hugo_app/features/roster/controller.dart';
import 'package:hugo_app/features/roster/screen.dart';
import 'package:hugo_app/realtime/event_stream.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

Bot _seedBot({
  required String id,
  required String name,
  String? placement = 'host',
  String? computerId,
}) {
  return Bot(
    id: id,
    name: name,
    placement: placement,
    computerId: computerId,
    approvalMode: 'ask',
  );
}

ShellPermissions _permissions(List<String> grants) =>
    ShellPermissions.fromPayload(<String, Object?>{'permissions': grants});

Widget _wrapRoster({
  required ShellPermissions permissions,
  Stream<HugoEvent>? events,
  bool realtime = false,
  void Function(Bot bot, String conversationId)? onOpenBot,
  ValueChanged<Channel>? onOpenChannel,
  VoidCallback? onNewBot,
}) {
  return ProviderScope(
    overrides: [
      rosterAutoLoadProvider.overrideWithValue(false),
      rosterRealtimeEnabledProvider.overrideWithValue(realtime),
      if (events != null) allEventsProvider.overrideWith((ref) => events),
      shellPermissionsProvider.overrideWith((ref) async => permissions),
    ],
    child: MaterialApp(
      theme: HugoTheme.dark(),
      home: Scaffold(
        body: RosterScreen(
          onOpenBot: onOpenBot,
          onOpenChannel: onOpenChannel,
          onNewBot: onNewBot,
        ),
      ),
    ),
  );
}

void main() {
  group('FL-ROSTER (S02 Roster)', () {
    testWidgets(
      'FL-ROSTER AC1 renders bots and channels and opens chat/channel on row tap',
      (WidgetTester tester) async {
        Bot? openedBot;
        String? openedConvId;
        Channel? openedChannel;

        await tester.pumpWidget(
          _wrapRoster(
            permissions: _permissions(const <String>['bot:read', 'bot:write']),
            onOpenBot: (Bot bot, String convId) {
              openedBot = bot;
              openedConvId = convId;
            },
            onOpenChannel: (Channel ch) => openedChannel = ch,
          ),
        );
        await tester.pumpAndSettle();

        final container = ProviderScope.containerOf(
          tester.element(find.byType(RosterScreen)),
        );
        container.read(rosterControllerProvider.notifier).setStateForTesting(
              RosterState(
                status: HugoScreenStatus.ready,
                bots: <Bot>[
                  _seedBot(
                    id: 'bot_atlas',
                    name: 'Atlas',
                    placement: 'companion',
                    computerId: 'comp_1',
                  ),
                  _seedBot(id: 'bot_nova', name: 'Nova', placement: 'host'),
                ],
                channels: <Channel>[
                  Channel(id: 'ch_ops', name: 'Ops Room'),
                ],
                presenceByBot: const <String, RosterBotPresence>{
                  'bot_atlas': RosterBotPresence(
                    online: true,
                    lastConversationId: 'conv_42',
                  ),
                },
              ),
            );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('roster-page')), findsOneWidget);
        expect(find.byKey(const Key('roster-row')), findsOneWidget);
        expect(find.text('Atlas'), findsOneWidget);
        expect(find.text('Nova'), findsOneWidget);
        expect(find.textContaining('Companion'), findsOneWidget);
        expect(find.text('#Ops Room'), findsOneWidget);

        await tester.tap(find.byKey(const Key('roster-row')));
        await tester.pumpAndSettle();
        expect(openedBot?.id, equals('bot_atlas'));
        expect(openedConvId, equals('conv_42'));

        await tester.tap(find.byKey(const Key('roster-channel-ch_ops')));
        await tester.pumpAndSettle();
        expect(openedChannel?.id, equals('ch_ops'));
      },
    );

    testWidgets(
      'FL-ROSTER AC2 applies live WebSocket events to CR-009 attention states, text status labels, and unread badges',
      (WidgetTester tester) async {
        final eventCtrl = StreamController<HugoEvent>.broadcast();
        addTearDown(eventCtrl.close);

        await tester.pumpWidget(
          _wrapRoster(
            permissions: _permissions(const <String>['bot:read', 'bot:write']),
            events: eventCtrl.stream,
            realtime: true,
          ),
        );
        await tester.pumpAndSettle();

        final container = ProviderScope.containerOf(
          tester.element(find.byType(RosterScreen)),
        );
        container.read(rosterControllerProvider.notifier).setStateForTesting(
              RosterState(
                status: HugoScreenStatus.ready,
                bots: <Bot>[_seedBot(id: 'bot_atlas', name: 'Atlas')],
              ),
            );
        await tester.pumpAndSettle();
        expect(find.text('Online'), findsWidgets);

        // RunStarted -> Working
        eventCtrl.add(
          RunStartedEvent(
            accountId: 'acct_acme',
            deviceId: 'dev_1',
            seq: 1,
            fence: 1,
            at: DateTime.utc(2026, 12, 12, 12, 0),
            botId: 'bot_atlas',
            runId: 'run_1',
            conversationId: 'conv_1',
            data: const RunStartedData(
              runId: 'run_1',
              status: 'running',
            ),
          ),
        );
        await tester.pumpAndSettle();
        expect(
          find.byKey(const Key('roster-status-bot_atlas')),
          findsOneWidget,
        );
        expect(find.text('Working'), findsWidgets);

        // ApprovalRequested -> Needs approval
        eventCtrl.add(
          ApprovalRequestedEvent(
            accountId: 'acct_acme',
            deviceId: 'dev_1',
            seq: 2,
            fence: 1,
            at: DateTime.utc(2026, 12, 12, 12, 1),
            botId: 'bot_atlas',
            runId: 'run_1',
            conversationId: 'conv_1',
            data: const ApprovalRequestedData(
              id: 'appr_1',
              kind: 'shell',
              summary: 'Run deploy script',
            ),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.text('Needs your input (1)'), findsOneWidget);

        // MessageCreated -> increments unread badge
        eventCtrl.add(
          MessageCreatedEvent(
            accountId: 'acct_acme',
            deviceId: 'dev_1',
            seq: 3,
            fence: 1,
            at: DateTime.utc(2026, 12, 12, 12, 2),
            botId: 'bot_atlas',
            conversationId: 'conv_1',
            data: const MessageCreatedData(
              id: 'msg_1',
              conversationId: 'conv_1',
              role: 'assistant',
              blocks: <EventMessageBlock>[],
            ),
          ),
        );
        await tester.pumpAndSettle();
        expect(
          find.byKey(const Key('roster-unread-bot_atlas')),
          findsOneWidget,
        );

        // BotPresenceEvent offline -> Offline text status pill
        eventCtrl.add(
          BotPresenceEvent(
            accountId: 'acct_acme',
            deviceId: 'dev_1',
            seq: 4,
            fence: 1,
            at: DateTime.utc(2026, 12, 12, 12, 3),
            botId: 'bot_atlas',
            data: const BotPresenceData(
              botId: 'bot_atlas',
              online: false,
            ),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.text('Offline'), findsOneWidget);
      },
    );

    testWidgets(
      'FL-ROSTER AC3 roster-filter filters visible bots and cmdk-open opens command palette when standalone',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        await tester.pumpWidget(
          _wrapRoster(
            permissions: _permissions(const <String>['bot:read', 'bot:write']),
          ),
        );
        await tester.pumpAndSettle();

        final container = ProviderScope.containerOf(
          tester.element(find.byType(RosterScreen)),
        );
        container.read(rosterControllerProvider.notifier).setStateForTesting(
              RosterState(
                status: HugoScreenStatus.ready,
                bots: <Bot>[
                  _seedBot(id: 'bot_working', name: 'Worker Bot'),
                  _seedBot(id: 'bot_down', name: 'Sleepy Bot'),
                ],
                presenceByBot: const <String, RosterBotPresence>{
                  'bot_working': RosterBotPresence(online: true, activeRuns: 1),
                  'bot_down': RosterBotPresence(online: false),
                },
              ),
            );
        await tester.pumpAndSettle();

        expect(find.text('Worker Bot'), findsOneWidget);
        expect(find.text('Sleepy Bot'), findsOneWidget);

        await tester.tap(find.byKey(const Key('roster-filter-working')));
        await tester.pumpAndSettle();
        expect(find.text('Worker Bot'), findsOneWidget);
        expect(find.text('Sleepy Bot'), findsNothing);

        await tester.tap(find.byKey(const Key('roster-filter')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('roster-filter-empty')), findsOneWidget);
        expect(find.textContaining('"Attention"'), findsOneWidget);

        expect(find.byKey(const Key('cmdk-open')), findsOneWidget);
        await tester.tap(find.byKey(const Key('cmdk-open')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('cmdk-input')), findsOneWidget);
      },
    );

    testWidgets(
      'FL-ROSTER AC4 gates roster-new-bot with getMyPermissions (owner sees it, viewer does not)',
      (WidgetTester tester) async {
        var newBotTapped = false;
        await tester.pumpWidget(
          _wrapRoster(
            permissions: _permissions(const <String>['bot:read', 'bot:write']),
            onNewBot: () => newBotTapped = true,
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('roster-new-bot')), findsOneWidget);
        await tester.tap(find.byKey(const Key('roster-new-bot')));
        expect(newBotTapped, isTrue);

        await tester.pumpWidget(const SizedBox.shrink());
        await tester.pumpWidget(
          _wrapRoster(
            permissions: _permissions(const <String>['bot:read']),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('roster-new-bot')), findsNothing);
      },
    );

    testWidgets(
      'FL-ROSTER AC5 renders all five states (loading, empty, error, ready, offline) with explicit text labels',
      (WidgetTester tester) async {
        await tester.pumpWidget(
          _wrapRoster(
            permissions: _permissions(const <String>['bot:read', 'bot:write']),
          ),
        );
        await tester.pumpAndSettle();

        final container = ProviderScope.containerOf(
          tester.element(find.byType(RosterScreen)),
        );
        final ctrl = container.read(rosterControllerProvider.notifier);

        for (final status in HugoScreenStatus.values) {
          ctrl.setStateForTesting(
            RosterState(
              status: status,
              bots: status == HugoScreenStatus.empty
                  ? const <Bot>[]
                  : <Bot>[_seedBot(id: 'bot_atlas', name: 'Atlas')],
              errorMessage: status == HugoScreenStatus.error
                  ? 'Permission denied (403).'
                  : null,
              isOffline: status == HugoScreenStatus.offline,
            ),
          );
          await tester.pumpAndSettle();

          expect(find.byKey(const Key('roster-page')), findsOneWidget);
          switch (status) {
            case HugoScreenStatus.loading:
              expect(
                find.byKey(const Key('screen-state-loading')),
                findsOneWidget,
              );
              expect(find.text('Loading'), findsOneWidget);
            case HugoScreenStatus.empty:
              expect(
                find.byKey(const Key('screen-state-empty')),
                findsOneWidget,
              );
              expect(find.text('Empty'), findsOneWidget);
            case HugoScreenStatus.error:
              expect(
                find.byKey(const Key('screen-state-error')),
                findsOneWidget,
              );
              expect(find.byKey(const Key('screen-error-retry')), findsOneWidget);
            case HugoScreenStatus.offline:
              expect(find.byKey(const Key('offline-banner')), findsOneWidget);
            case HugoScreenStatus.ready:
              expect(
                find.byKey(const Key('screen-state-ready')),
                findsOneWidget,
              );
              expect(find.text('Atlas'), findsOneWidget);
          }
        }
      },
    );

    test(
      'FL-ROSTER AC6 satisfies NFR constraints (no vendor SDKs, no role checks, no cross-feature imports)',
      () {
        final dir = Directory('lib/features/roster');
        final files = dir
            .listSync(recursive: true)
            .whereType<File>()
            .where((File f) => f.path.endsWith('.dart'))
            .toList();
        expect(files, isNotEmpty);
        final forbiddenRole = RegExp(
          r'''\b(user|member|account)\.role\b|\brole\s*[!=]=\s*['"](owner|admin|operator|viewer)['"]|\b(isAdmin|isOwner|isOperator)\b''',
        );
        final forbiddenDto = RegExp(r'factory\s+\w+\.fromJson\s*\(');
        final crossFeature = RegExp(r'\.\./(login|chat|bot_panel|create_bot)/');
        for (final file in files) {
          final src = file.readAsStringSync();
          expect(forbiddenRole.hasMatch(src), isFalse, reason: file.path);
          expect(forbiddenDto.hasMatch(src), isFalse, reason: file.path);
          expect(crossFeature.hasMatch(src), isFalse, reason: file.path);
        }
      },
    );
  });
}

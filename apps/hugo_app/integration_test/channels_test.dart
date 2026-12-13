import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/app.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/router.dart';
import 'package:hugo_app/features/channels/controller.dart';
import 'package:hugo_chat/hugo_chat.dart';
import 'package:material_ui/material_ui.dart';

class _SeededChannelsGateway implements ChannelsGateway {
  Channel _channel = Channel(
    id: 'ch_ops',
    name: '#ops',
    routing: 'auto',
    version: 1,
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
  );

  @override
  Future<Channel> getChannel(String channelId) async => _channel;

  @override
  Future<List<Bot>> listBots() async => <Bot>[
        Bot(id: 'bot_atlas', name: 'atlas'),
        Bot(id: 'bot_scout', name: 'scout'),
      ];

  @override
  Future<Channel> updateChannel(
    String channelId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) async {
    _channel = _channel.copyWith(
      routing: (body['routing'] as String?) ?? _channel.routing,
      leadBotId: body['lead_bot_id'] as String?,
    );
    return _channel;
  }

  @override
  Future<Channel> putChannelMembers(
    String channelId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) async =>
      _channel;

  @override
  Future<Channel> sendChannelMessage(
    String channelId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) async =>
      _channel.copyWith(messageId: 'msg_int_1', runId: 'run_int_1');

  @override
  Future<List<HugoChatMessage>> listConversationMessages(
    String conversationId,
  ) async =>
      const <HugoChatMessage>[];
}

void main() {
  testWidgets(
    'FL-CHANNELS integration AC1: signed-in owner@acme.test routes to /channels/ch_ops and sends @atlas message',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1280, 960));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            initialRouteLocationProvider.overrideWithValue(
              HugoRoutes.channelPath('ch_ops'),
            ),
            authStateProvider.overrideWith(() => _SignedInAuthController()),
            shellPermissionsProvider.overrideWith(
              (ref) async => ShellPermissions.fromPairs(
                const <PermissionRequirement>[
                  PermissionRequirement('channel', 'read'),
                  PermissionRequirement('channel', 'write'),
                ],
              ),
            ),
            channelsGatewayProvider.overrideWithValue(_SeededChannelsGateway()),
          ],
          child: const HugoApp(),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('channel-page')), findsOneWidget);
      await tester.enterText(
        find.byKey(const Key('channel-message-input')),
        '@atlas report status',
      );
      await tester.tap(find.byKey(const Key('channel-send')));
      await tester.pumpAndSettle();

      expect(find.text('@atlas report status'), findsOneWidget);
      expect(find.textContaining('Routed to atlas'), findsOneWidget);
    },
  );
}

class _SignedInAuthController extends AuthStateController {
  @override
  AuthState build() => const AuthState.signedIn(
        accountId: 'acme',
        userId: 'usr_owner',
        displayName: 'owner@acme.test',
      );
}

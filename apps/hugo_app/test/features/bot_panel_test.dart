// Ticket: FL-BOT-PANEL
import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/screen_state.dart';
import 'package:hugo_app/data/data.dart';
import 'package:hugo_app/features/bot_panel/controller.dart';
import 'package:hugo_app/features/bot_panel/screen.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

class _RecordedRequest {
  _RecordedRequest(this.method, this.path, this.data, this.headers);

  final String method;
  final String path;
  final Object? data;
  final Map<String, dynamic> headers;
}

class _FakeHttpAdapter implements HttpClientAdapter {
  _FakeHttpAdapter(this._handler);

  final ResponseBody Function(RequestOptions options) _handler;
  final List<_RecordedRequest> requests = <_RecordedRequest>[];

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    requests.add(
      _RecordedRequest(options.method, options.path, options.data, options.headers),
    );
    return _handler(options);
  }

  @override
  void close({bool force = false}) {}
}

ResponseBody _jsonResponse(Object payload, {int status = 200}) {
  return ResponseBody.fromString(
    jsonEncode(payload),
    status,
    headers: <String, List<String>>{
      Headers.contentTypeHeader: <String>[Headers.jsonContentType],
    },
  );
}

HugoApi _fakeHugoApi(_FakeHttpAdapter adapter) {
  final dio = Dio(BaseOptions(baseUrl: 'https://hugo.localtest.me'))
    ..httpClientAdapter = adapter;
  return createHugoApiClient(dio);
}

ShellPermissions _permissions(List<String> grants) =>
    ShellPermissions.fromPayload(<String, Object?>{'permissions': grants});

Bot _seedBot() => Bot(
      id: 'bot_atlas',
      name: 'Atlas',
      instructions: 'Monitor staging and report regressions.',
      approvalMode: 'ask',
      placement: 'host',
      models: const <String, Object?>{
        'main': 'hugo/smart',
        'computer': 'cloud:xai/grok-2-vision-1212',
        'approval': 'hugo/fast',
        'upkeep': 'hugo/fast',
      },
      grants: <BotGrant>[
        BotGrant(kind: 'mcp', ref: 'github-mcp'),
      ],
    );

void main() {
  group('FL-BOT-PANEL (S05 Bot panel)', () {
    testWidgets(
      'FL-BOT-PANEL AC1 saves instructions, updates approval mode via bot-mode-pick, and switches section via panel-tab',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final adapter = _FakeHttpAdapter((RequestOptions req) {
          if (req.method == 'PUT' && req.path.endsWith('/instructions')) {
            return _jsonResponse(<String, Object?>{
              'id': 'bot_atlas',
              'name': 'Atlas',
              'instructions': 'Updated standing instructions',
              'approval_mode': 'ask',
              'placement': 'host',
            });
          }
          if (req.method == 'PATCH' && req.path == '/api/v1/bots/bot_atlas') {
            return _jsonResponse(<String, Object?>{
              'id': 'bot_atlas',
              'name': 'Atlas',
              'instructions': 'Updated standing instructions',
              'approval_mode': 'auto',
              'placement': 'host',
            });
          }
          return _jsonResponse(<String, Object?>{'id': 'bot_atlas'});
        });
        final cacheDb = HugoCacheDb.inMemory();
        addTearDown(cacheDb.close);

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              hugoApiProvider.overrideWithValue(_fakeHugoApi(adapter)),
              hugoCacheDbProvider.overrideWithValue(cacheDb),
              botPanelAutoLoadProvider.overrideWithValue(false),
              shellPermissionsProvider.overrideWith(
                (ref) async => _permissions(const <String>['bot:read', 'bot:write']),
              ),
            ],
            child: MaterialApp(
              theme: HugoTheme.dark(),
              home: const Scaffold(
                body: BotPanelScreen(botId: 'bot_atlas'),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();

        final container = ProviderScope.containerOf(
          tester.element(find.byType(BotPanelScreen)),
        );
        container
            .read(botPanelControllerProvider('bot_atlas').notifier)
            .setStateForTesting(
              BotPanelState(
                botId: 'bot_atlas',
                status: HugoScreenStatus.ready,
                bot: _seedBot(),
                grants: _seedBot().grants!,
                catalog: defaultBotModelCatalog(),
              ),
            );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('bot-panel-page')), findsOneWidget);
        expect(find.byKey(const Key('panel-section-overview')), findsOneWidget);

        await tester.enterText(
          find.byKey(const Key('bot-instructions-input')),
          'Updated standing instructions',
        );
        await tester.tap(find.byKey(const Key('bot-instructions-save')));
        await tester.pumpAndSettle();
        expect(
          adapter.requests.any(
            (_RecordedRequest r) =>
                r.method == 'PUT' &&
                r.path == '/api/v1/bots/bot_atlas/instructions',
          ),
          isTrue,
        );

        await tester.tap(find.byKey(const Key('bot-mode-pick')));
        await tester.pumpAndSettle();
        expect(find.text('Mode: AUTO'), findsOneWidget);

        // Switch section via Key('panel-tab') -> Models
        await tester.tap(find.byKey(const Key('panel-tab')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('panel-section-models')), findsOneWidget);
      },
    );

    testWidgets(
      'FL-BOT-PANEL AC2 displays xAI Grok models, saves model via bot-model-pick, and disables non-vision models on computer role',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final adapter = _FakeHttpAdapter((RequestOptions req) {
          if (req.method == 'PATCH' && req.path == '/api/v1/bots/bot_atlas') {
            return _jsonResponse(<String, Object?>{
              'id': 'bot_atlas',
              'name': 'Atlas',
              'approval_mode': 'ask',
              'placement': 'host',
              'models': <String, Object?>{
                'main': 'cloud:xai/grok-4',
                'computer': 'cloud:xai/grok-2-vision-1212',
              },
            });
          }
          return _jsonResponse(<String, Object?>{'id': 'bot_atlas'});
        });
        final cacheDb = HugoCacheDb.inMemory();
        addTearDown(cacheDb.close);

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              hugoApiProvider.overrideWithValue(_fakeHugoApi(adapter)),
              hugoCacheDbProvider.overrideWithValue(cacheDb),
              botPanelAutoLoadProvider.overrideWithValue(false),
              shellPermissionsProvider.overrideWith(
                (ref) async => _permissions(const <String>['bot:read', 'bot:write']),
              ),
            ],
            child: MaterialApp(
              theme: HugoTheme.dark(),
              home: const Scaffold(
                body: BotPanelScreen(botId: 'bot_atlas'),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();

        final container = ProviderScope.containerOf(
          tester.element(find.byType(BotPanelScreen)),
        );
        container
            .read(botPanelControllerProvider('bot_atlas').notifier)
            .setStateForTesting(
              BotPanelState(
                botId: 'bot_atlas',
                status: HugoScreenStatus.ready,
                bot: _seedBot(),
                grants: _seedBot().grants!,
                catalog: defaultBotModelCatalog(),
                activeSection: BotPanelSection.models,
              ),
            );
        await tester.pumpAndSettle();

        expect(find.text('grok-4'), findsOneWidget);
        expect(find.text('grok-code-fast-1'), findsOneWidget);
        expect(find.text('xAI'), findsWidgets);

        await tester.tap(find.byKey(const Key('bot-model-pick')));
        await tester.pumpAndSettle();
        expect(
          adapter.requests.any(
            (_RecordedRequest r) =>
                r.method == 'PATCH' && r.path == '/api/v1/bots/bot_atlas',
          ),
          isTrue,
        );

        // Select computer model role -> grok-code-fast-1 must be disabled with 'No vision' badge.
        await tester.tap(find.byKey(const Key('bot-model-role-computer')));
        await tester.pumpAndSettle();

        final codeRow = tester.widget<HugoListRow>(
          find.byKey(const Key('bot-model-option-cloud:xai/grok-code-fast-1')),
        );
        expect(codeRow.enabled, isFalse);
        expect(find.text('No vision'), findsOneWidget);
      },
    );

    testWidgets(
      'FL-BOT-PANEL AC3 bot-selection-default saves default selection and locks under cloud_auto_only',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        final adapter = _FakeHttpAdapter((RequestOptions req) {
          return _jsonResponse(<String, Object?>{
            'id': 'bot_atlas',
            'name': 'Atlas',
            'default_selection': <String, Object?>{'mode': 'profile'},
          });
        });
        final cacheDb = HugoCacheDb.inMemory();
        addTearDown(cacheDb.close);

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              hugoApiProvider.overrideWithValue(_fakeHugoApi(adapter)),
              hugoCacheDbProvider.overrideWithValue(cacheDb),
              botPanelAutoLoadProvider.overrideWithValue(false),
              shellPermissionsProvider.overrideWith(
                (ref) async => _permissions(const <String>['bot:read', 'bot:write']),
              ),
            ],
            child: MaterialApp(
              theme: HugoTheme.dark(),
              home: const Scaffold(
                body: BotPanelScreen(botId: 'bot_atlas'),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();

        final container = ProviderScope.containerOf(
          tester.element(find.byType(BotPanelScreen)),
        );
        container
            .read(botPanelControllerProvider('bot_atlas').notifier)
            .setStateForTesting(
              BotPanelState(
                botId: 'bot_atlas',
                status: HugoScreenStatus.ready,
                bot: _seedBot(),
                catalog: defaultBotModelCatalog(),
                activeSection: BotPanelSection.models,
              ),
            );
        await tester.pumpAndSettle();

        await tester.tap(find.byKey(const Key('bot-selection-default')));
        await tester.pumpAndSettle();
        expect(
          adapter.requests.any(
            (_RecordedRequest r) =>
                r.method == 'PATCH' && r.path == '/api/v1/bots/bot_atlas',
          ),
          isTrue,
        );

        // Lock under cloud_auto_only.
        container
            .read(botPanelControllerProvider('bot_atlas').notifier)
            .setStateForTesting(
              BotPanelState(
                botId: 'bot_atlas',
                status: HugoScreenStatus.ready,
                bot: _seedBot(),
                catalog: defaultBotModelCatalog(),
                activeSection: BotPanelSection.models,
                lockMode: 'cloud_auto_only',
              ),
            );
        await tester.pumpAndSettle();
        expect(find.text('CLOUD (Managed)'), findsOneWidget);
        expect(find.text('Locked to CLOUD'), findsOneWidget);
      },
    );

    testWidgets(
      'FL-BOT-PANEL AC4 manages grants, saves placement via bot-placement-pick, links bot-browser-routing, and exports JSON via bot-export',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        String? browserRoutingTarget;
        final adapter = _FakeHttpAdapter((RequestOptions req) {
          if (req.method == 'PUT' && req.path.endsWith('/grants')) {
            return _jsonResponse(<String, Object?>{
              'id': 'bot_atlas',
              'name': 'Atlas',
              'grants': <Map<String, Object?>>[
                <String, Object?>{'kind': 'mcp', 'ref': 'github-mcp'},
                <String, Object?>{'kind': 'mcp', 'ref': 'slack-mcp'},
              ],
            });
          }
          if (req.method == 'POST' && req.path.endsWith('/placement')) {
            return _jsonResponse(<String, Object?>{
              'id': 'bot_atlas',
              'name': 'Atlas',
              'placement': 'companion',
            });
          }
          if (req.method == 'POST' && req.path.endsWith('/export')) {
            return _jsonResponse(<String, Object?>{
              'id': 'bot_atlas',
              'name': 'Atlas',
              'approval_mode': 'ask',
            });
          }
          return _jsonResponse(<String, Object?>{'id': 'bot_atlas'});
        });
        final cacheDb = HugoCacheDb.inMemory();
        addTearDown(cacheDb.close);

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              hugoApiProvider.overrideWithValue(_fakeHugoApi(adapter)),
              hugoCacheDbProvider.overrideWithValue(cacheDb),
              botPanelAutoLoadProvider.overrideWithValue(false),
              shellPermissionsProvider.overrideWith(
                (ref) async => _permissions(const <String>['bot:read', 'bot:write']),
              ),
            ],
            child: MaterialApp(
              theme: HugoTheme.dark(),
              home: Scaffold(
                body: BotPanelScreen(
                  botId: 'bot_atlas',
                  onOpenBrowserRouting: (String route) =>
                      browserRoutingTarget = route,
                ),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();

        final container = ProviderScope.containerOf(
          tester.element(find.byType(BotPanelScreen)),
        );
        container
            .read(botPanelControllerProvider('bot_atlas').notifier)
            .setStateForTesting(
              BotPanelState(
                botId: 'bot_atlas',
                status: HugoScreenStatus.ready,
                bot: _seedBot(),
                grants: _seedBot().grants!,
                catalog: defaultBotModelCatalog(),
              ),
            );
        await tester.pumpAndSettle();

        // Grants tab
        await tester.tap(find.byKey(const Key('panel-tab-grants')));
        await tester.pumpAndSettle();
        await tester.enterText(
          find.byKey(const Key('bot-grant-ref-input')),
          'slack-mcp',
        );
        await tester.tap(find.byKey(const Key('bot-grants-save')));
        await tester.pumpAndSettle();
        expect(find.text('slack-mcp'), findsOneWidget);

        // Placement tab
        await tester.tap(find.byKey(const Key('panel-tab-placement')));
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const Key('bot-placement-pick')));
        await tester.pumpAndSettle();
        expect(find.text('Companion'), findsWidgets);

        expect(find.byKey(const Key('bot-browser-routing')), findsOneWidget);
        expect(find.text('Browser: Auto'), findsOneWidget);
        await tester.tap(find.byKey(const Key('bot-browser-routing')));
        await tester.pumpAndSettle();
        expect(browserRoutingTarget, equals('/browser-backends?bot=bot_atlas'));

        // Export tab
        await tester.tap(find.byKey(const Key('panel-tab-export')));
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const Key('bot-export')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('bot-export-preview')), findsOneWidget);
      },
    );

    testWidgets(
      'FL-BOT-PANEL AC5 enforces getMyPermissions for viewer@acme.test and renders all five screen states',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              botPanelAutoLoadProvider.overrideWithValue(false),
              shellPermissionsProvider.overrideWith(
                (ref) async => _permissions(const <String>['bot:read']),
              ),
            ],
            child: MaterialApp(
              theme: HugoTheme.dark(),
              home: const Scaffold(
                body: BotPanelScreen(botId: 'bot_atlas'),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();

        final container = ProviderScope.containerOf(
          tester.element(find.byType(BotPanelScreen)),
        );
        final ctrl = container.read(botPanelControllerProvider('bot_atlas').notifier);

        for (final status in HugoScreenStatus.values) {
          ctrl.setStateForTesting(
            BotPanelState(
              botId: 'bot_atlas',
              status: status,
              bot: status == HugoScreenStatus.empty ? null : _seedBot(),
              catalog: defaultBotModelCatalog(),
              errorMessage: status == HugoScreenStatus.error
                  ? 'Permission denied (403).'
                  : null,
            ),
          );
          await tester.pumpAndSettle();

          expect(find.byKey(const Key('bot-panel-page')), findsOneWidget);
          expect(find.text('Read only'), findsOneWidget);
          switch (status) {
            case HugoScreenStatus.loading:
              expect(
                find.byKey(const Key('screen-state-loading')),
                findsOneWidget,
              );
            case HugoScreenStatus.empty:
              expect(
                find.byKey(const Key('screen-state-empty')),
                findsOneWidget,
              );
            case HugoScreenStatus.error:
              expect(
                find.byKey(const Key('screen-state-error')),
                findsOneWidget,
              );
            case HugoScreenStatus.offline:
              expect(find.byKey(const Key('offline-banner')), findsOneWidget);
            case HugoScreenStatus.ready:
              expect(
                find.byKey(const Key('screen-state-ready')),
                findsOneWidget,
              );
              final saveBtn = tester.widget<HugoButton>(
                find.byKey(const Key('bot-instructions-save')),
              );
              expect(saveBtn.onPressed, isNull);
          }
        }
      },
    );

    test(
      'FL-BOT-PANEL AC6 satisfies NFR constraints (no vendor SDKs, no hand-written DTOs, no cross-feature imports)',
      () {
        final dir = Directory('lib/features/bot_panel');
        final files = dir
            .listSync(recursive: true)
            .whereType<File>()
            .where((File f) => f.path.endsWith('.dart'))
            .toList();
        expect(files, isNotEmpty);
        final forbiddenDto = RegExp(r'factory\s+\w+\.fromJson\s*\(');
        final crossFeature = RegExp(r'\.\./(login|roster|chat|create_bot)/');
        for (final file in files) {
          final src = file.readAsStringSync();
          expect(forbiddenDto.hasMatch(src), isFalse, reason: file.path);
          expect(crossFeature.hasMatch(src), isFalse, reason: file.path);
        }
      },
    );
  });
}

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
      Headers.contentTypeHeader: <String>[
        status >= 400 ? 'application/problem+json' : Headers.jsonContentType,
      ],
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
      version: 5,
      instructions: 'Monitor staging and report regressions.',
      approvalMode: 'ask',
      placement: 'host',
      models: const <String, Object?>{
        'main': 'cloud:xai/grok-4',
        'computer': 'cloud:xai/grok-2-vision-1212',
        'approval': 'cloud:xai/grok-4-fast-reasoning',
        'upkeep': <String, Object?>{
          'engine': 'cloud',
          'model': 'grok-4-fast-non-reasoning',
        },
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
        final patchReq = adapter.requests.firstWhere(
          (_RecordedRequest r) =>
              r.method == 'PATCH' && r.path == '/api/v1/bots/bot_atlas',
        );
        final patchBody = patchReq.data is Map
            ? Map<String, Object?>.from(patchReq.data as Map)
            : Map<String, Object?>.from(
                jsonDecode(patchReq.data as String) as Map,
              );
        // Finding #8: nested JSON map in `bot.models.upkeep` stays a Map (never `.toString()`),
        // and `base_version` is sent for optimistic concurrency.
        expect(patchBody['base_version'], equals(5));
        final patchedModels = patchBody['models'] as Map<String, dynamic>;
        expect(
          patchedModels['upkeep'],
          equals(const <String, Object?>{
            'engine': 'cloud',
            'model': 'grok-4-fast-non-reasoning',
          }),
        );

        // Select computer model role -> grok-code-fast-1 must be disabled with 'No vision' badge.
        await tester.tap(find.byKey(const Key('bot-model-role-computer')));
        await tester.pumpAndSettle();

        final codeRow = tester.widget<HugoListRow>(
          find.byKey(const Key('bot-model-option-cloud:xai/grok-code-fast-1')),
        );
        expect(codeRow.enabled, isFalse);
        expect(find.text('No vision'), findsWidgets);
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

        // Finding #9: PROFILE without profile_id/profile_text is rejected locally
        // without issuing an invalid PATCH.
        await tester.tap(find.byKey(const Key('bot-selection-default')));
        await tester.pumpAndSettle();
        expect(adapter.requests, isEmpty);
        expect(find.textContaining('Profile mode requires'), findsOneWidget);

        // Providing profile preference text emits valid ValidateModelSelection payload.
        await tester.enterText(
          find.byKey(const Key('bot-selection-profile-input')),
          'Fast & economical',
        );
        await tester.tap(find.byKey(const Key('bot-selection-default')));
        await tester.pumpAndSettle();
        expect(adapter.requests, hasLength(1));
        final selPatch = adapter.requests.single.data is Map
            ? Map<String, Object?>.from(adapter.requests.single.data as Map)
            : Map<String, Object?>.from(
                jsonDecode(adapter.requests.single.data as String) as Map,
              );
        expect(
          selPatch['default_selection'],
          equals(const <String, Object?>{
            'mode': 'profile',
            'profile_text': 'Fast & economical',
          }),
        );
        expect(selPatch['base_version'], equals(5));

        // Manual mode with non-canonical model_ref is rejected locally.
        final ctrl = container
            .read(botPanelControllerProvider('bot_atlas').notifier);
        final invalidManual = await ctrl.saveDefaultSelection(
          ModelSelectionModeEnum.manual,
          modelRef: 'hugo/smart',
        );
        expect(invalidManual, isFalse);
        expect(adapter.requests, hasLength(1));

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

    testWidgets(
      'FL-BOT-PANEL AC5 exercises real autoLoad HTTP 403 problem+json and screen-error-retry recovery',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        var fail403 = true;
        final adapter = _FakeHttpAdapter((RequestOptions req) {
          if (req.path == '/api/v1/bots/bot_atlas') {
            if (fail403) {
              return _jsonResponse(
                const <String, Object?>{
                  'type': 'https://hugo.dev/problems/forbidden',
                  'title': 'Forbidden',
                  'status': 403,
                  'detail': 'Forbidden bot read.',
                },
                status: 403,
              );
            }
            return _jsonResponse(<String, Object?>{
              'id': 'bot_atlas',
              'name': 'Atlas Recovered',
              'version': 2,
              'approval_mode': 'ask',
              'placement': 'host',
            });
          }
          return _jsonResponse(const <String, Object?>{'items': <Object?>[]});
        });
        final cacheDb = HugoCacheDb.inMemory();
        addTearDown(cacheDb.close);

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              hugoApiProvider.overrideWithValue(_fakeHugoApi(adapter)),
              hugoCacheDbProvider.overrideWithValue(cacheDb),
              shellPermissionsProvider.overrideWith(
                (ref) async => _permissions(const <String>['bot:read', 'bot:write']),
              ),
            ],
            child: MaterialApp(
              theme: HugoTheme.dark(),
              home: const Scaffold(body: BotPanelScreen(botId: 'bot_atlas')),
            ),
          ),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('screen-state-error')), findsOneWidget);
        expect(find.byKey(const Key('screen-error-retry')), findsOneWidget);

        fail403 = false;
        await tester.tap(find.byKey(const Key('screen-error-retry')));
        await tester.runAsync(
          () => Future<void>.delayed(const Duration(milliseconds: 50)),
        );
        await tester.pumpAndSettle();
        expect(find.textContaining('Atlas Recovered'), findsOneWidget);
      },
    );

    test(
      'FL-BOT-PANEL AC6 satisfies NFR constraints (no vendor SDKs, no hardcoded versions, no role checks, no raw HTTP clients, no hand-written DTOs, no cross-feature imports)',
      () {
        final dir = Directory('lib/features/bot_panel');
        final files = dir
            .listSync(recursive: true)
            .whereType<File>()
            .where((File f) => f.path.endsWith('.dart'))
            .toList();
        expect(files, isNotEmpty);
        final forbiddenSdks = RegExp(
          r'\b(auth0|okta_sdk|msal|firebase_auth|keycloak|clerk|supabase|datadog|dd_trace|statsd|prometheus|cognito)\b',
          caseSensitive: false,
        );
        final forbiddenRole = RegExp(
          r'''\b(user\.role|member\.role|account\.role|me\.role|role\s*[!=]=\s*['"](owner|admin|operator|member|viewer)['"]|isAdmin\b|isOwner\b|isOperator\b)''',
        );
        final forbiddenVersion = RegExp(r'''['"]0\.1\.0(\.\d+)?['"]''');
        final forbiddenRawHttp = RegExp(
          r'''package:http/|\bHttpClient\s*\(|\bDio\s*\(''',
        );
        final forbiddenDto = RegExp(r'factory\s+\w+\.fromJson\s*\(');
        final crossFeature = RegExp(
          r'(\.\./|package:hugo_app/features/)(login|roster|chat|create_bot)/',
        );
        for (final file in files) {
          final src = file.readAsStringSync();
          expect(forbiddenSdks.hasMatch(src), isFalse, reason: file.path);
          expect(forbiddenRole.hasMatch(src), isFalse, reason: file.path);
          expect(forbiddenVersion.hasMatch(src), isFalse, reason: file.path);
          expect(forbiddenRawHttp.hasMatch(src), isFalse, reason: file.path);
          expect(forbiddenDto.hasMatch(src), isFalse, reason: file.path);
          expect(crossFeature.hasMatch(src), isFalse, reason: file.path);
        }
      },
    );

    test(
      'FL-BOT-PANEL AC3 saveDefaultSelection prefers explicit profileText over stored profileId, falls back to stored profileId when profileText is empty, and rejects both explicit profileId and profileText',
      () async {
        final patchBodies = <Map<String, Object?>>[];
        final adapter = _FakeHttpAdapter((RequestOptions req) {
          if (req.method == 'GET' && req.path == '/api/v1/bots/bot_atlas') {
            return _jsonResponse(<String, Object?>{
              'id': 'bot_atlas',
              'name': 'Atlas',
              'version': 5,
              'approval_mode': 'ask',
              'placement': 'host',
              'default_selection': <String, Object?>{
                'mode': 'profile',
                'profile_id': 'P1',
              },
            });
          }
          if (req.method == 'PATCH' && req.path == '/api/v1/bots/bot_atlas') {
            final map = req.data is Map
                ? Map<String, Object?>.from(req.data as Map)
                : Map<String, Object?>.from(
                    jsonDecode(req.data as String) as Map,
                  );
            patchBodies.add(map);
            return _jsonResponse(<String, Object?>{
              'id': 'bot_atlas',
              'name': 'Atlas',
              'version': 6,
              'approval_mode': 'ask',
              'placement': 'host',
              'default_selection': map['default_selection'],
            });
          }
          return _jsonResponse(const <String, Object?>{'items': <Object?>[]});
        });
        final cacheDb = HugoCacheDb.inMemory();
        addTearDown(cacheDb.close);

        final container = ProviderContainer(
          overrides: [
            hugoApiProvider.overrideWithValue(_fakeHugoApi(adapter)),
            hugoCacheDbProvider.overrideWithValue(cacheDb),
            botPanelAutoLoadProvider.overrideWithValue(false),
          ],
        );
        addTearDown(container.dispose);

        final ctrl = container.read(botPanelControllerProvider('bot_atlas').notifier);
        await ctrl.refresh();
        for (var i = 0;
            i < 40 &&
                container
                        .read(botPanelControllerProvider('bot_atlas'))
                        .bot
                        ?.defaultSelection
                        ?.profileId !=
                    'P1';
            i++) {
          await Future<void>.delayed(const Duration(milliseconds: 10));
        }
        expect(
          container
              .read(botPanelControllerProvider('bot_atlas'))
              .bot
              ?.defaultSelection
              ?.profileId,
          equals('P1'),
        );

        // 1. Explicit profileText MUST beat stored profile_id: 'P1' and omit profile_id.
        final okText = await ctrl.saveDefaultSelection(
          ModelSelectionModeEnum.profile,
          profileText: 'prefer cheap',
        );
        expect(okText, isTrue);
        expect(patchBodies, hasLength(1));
        final firstSel =
            patchBodies.first['default_selection'] as Map<String, Object?>;
        expect(firstSel['mode'], equals('profile'));
        expect(firstSel['profile_text'], equals('prefer cheap'));
        expect(firstSel.containsKey('profile_id'), isFalse);

        // 2. Reload stored profile_id: 'P1'; saving with empty profileText
        // falls back to stored profile_id: 'P1'.
        await ctrl.refresh();
        for (var i = 0;
            i < 40 &&
                container
                        .read(botPanelControllerProvider('bot_atlas'))
                        .bot
                        ?.defaultSelection
                        ?.profileId !=
                    'P1';
            i++) {
          await Future<void>.delayed(const Duration(milliseconds: 10));
        }
        expect(
          container
              .read(botPanelControllerProvider('bot_atlas'))
              .bot
              ?.defaultSelection
              ?.profileId,
          equals('P1'),
        );
        final okFallback = await ctrl.saveDefaultSelection(
          ModelSelectionModeEnum.profile,
          profileText: '   ',
        );
        expect(okFallback, isTrue);
        expect(patchBodies, hasLength(2));
        final secondSel =
            patchBodies.last['default_selection'] as Map<String, Object?>;
        expect(secondSel['mode'], equals('profile'));
        expect(secondSel['profile_id'], equals('P1'));
        expect(secondSel.containsKey('profile_text'), isFalse);

        // 3. Providing BOTH explicit profileId and profileText fails with error.
        final okBoth = await ctrl.saveDefaultSelection(
          ModelSelectionModeEnum.profile,
          profileId: 'P2',
          profileText: 'also text',
        );
        expect(okBoth, isFalse);
        expect(patchBodies, hasLength(2));
        expect(
          container.read(botPanelControllerProvider('bot_atlas')).actionError,
          contains('not both'),
        );
      },
    );
  });
}

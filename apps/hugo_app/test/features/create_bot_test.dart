// Ticket: FL-CREATE-BOT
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
import 'package:hugo_app/features/create_bot/controller.dart';
import 'package:hugo_app/features/create_bot/screen.dart';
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

class _FakeRegistryGateway implements CreateBotRegistryGateway {
  _FakeRegistryGateway(this.items);

  final List<RegistryPlugin> items;

  @override
  Future<List<RegistryPlugin>> searchTemplates({String? query}) async => items;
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

void main() {
  group('FL-CREATE-BOT (S06 Create a bot)', () {
    testWidgets(
      'FL-CREATE-BOT AC1 describe a job shows clarifying question cards, creates bot with Idempotency-Key on newbot-accept, and navigates to chat',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 1000);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        CreatedBotNavigation? createdNav;
        final adapter = _FakeHttpAdapter((RequestOptions req) {
          if (req.method == 'POST' && req.path == '/api/v1/bots') {
            return _jsonResponse(<String, Object?>{
              'id': 'bot_triage_1',
              'name': 'Triage Support Tickets',
              'approval_mode': 'ask',
              'placement': 'host',
            });
          }
          if (req.method == 'POST' &&
              req.path == '/api/v1/bots/bot_triage_1/conversations') {
            return _jsonResponse(<String, Object?>{
              'id': 'conv_welcome_1',
              'bot_id': 'bot_triage_1',
              'title': 'Welcome',
            });
          }
          return _jsonResponse(<String, Object?>{});
        });
        final cacheDb = HugoCacheDb.inMemory();
        addTearDown(cacheDb.close);

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              hugoApiProvider.overrideWithValue(_fakeHugoApi(adapter)),
              hugoCacheDbProvider.overrideWithValue(cacheDb),
              createBotAutoLoadProvider.overrideWithValue(false),
              createBotRegistryGatewayProvider.overrideWithValue(
                _FakeRegistryGateway(const <RegistryPlugin>[]),
              ),
              shellPermissionsProvider.overrideWith(
                (ref) async => _permissions(const <String>['bot:read', 'bot:write']),
              ),
            ],
            child: MaterialApp(
              theme: HugoTheme.dark(),
              home: Scaffold(
                body: CreateBotScreen(
                  onBotCreated: (CreatedBotNavigation nav) => createdNav = nav,
                ),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('new-bot-page')), findsOneWidget);

        await tester.enterText(
          find.byKey(const Key('newbot-describe-input')),
          'Triage support tickets each morning and draft replies',
        );
        await tester.tap(find.byKey(const Key('newbot-describe-send')));
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('newbot-question-approval_mode')), findsOneWidget);
        expect(find.byKey(const Key('newbot-question-placement')), findsOneWidget);
        expect(find.byKey(const Key('newbot-draft-card')), findsOneWidget);

        await tester.ensureVisible(find.byKey(const Key('newbot-accept')));
        await tester.tap(find.byKey(const Key('newbot-accept')));
        await tester.pumpAndSettle();

        final createReq = adapter.requests.firstWhere(
          (_RecordedRequest r) => r.method == 'POST' && r.path == '/api/v1/bots',
        );
        expect(createReq.headers['Idempotency-Key'], isNotEmpty);
        expect(createdNav?.bot.id, equals('bot_triage_1'));
        expect(createdNav?.chatRoute, equals('/bots/bot_triage_1/c/conv_welcome_1'));
      },
    );

    testWidgets(
      'FL-CREATE-BOT AC2 loads registry templates and prefills draft on newbot-template tap',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 1000);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              createBotAutoLoadProvider.overrideWithValue(true),
              createBotRegistryGatewayProvider.overrideWithValue(
                _FakeRegistryGateway(<RegistryPlugin>[
                  RegistryPlugin(
                    name: 'hugo/release-captain',
                    description: 'Monitors release pipelines and prepares changelogs.',
                    verified: true,
                  ),
                  RegistryPlugin(
                    name: 'acme/oncall-buddy',
                    description: 'Summarizes alerts and suggests mitigations.',
                  ),
                ]),
              ),
              shellPermissionsProvider.overrideWith(
                (ref) async => _permissions(const <String>['bot:read', 'bot:write']),
              ),
            ],
            child: MaterialApp(
              theme: HugoTheme.dark(),
              home: const Scaffold(
                body: CreateBotScreen(),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('newbot-template')), findsOneWidget);
        expect(find.text('hugo/release-captain'), findsOneWidget);
        expect(find.text('Verified'), findsOneWidget);

        await tester.ensureVisible(find.byKey(const Key('newbot-template')));
        await tester.tap(find.byKey(const Key('newbot-template')));
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('newbot-draft-card')), findsOneWidget);
        expect(
          find.textContaining('Prefilled from template hugo/release-captain'),
          findsOneWidget,
        );
      },
    );

    testWidgets(
      'FL-CREATE-BOT AC3 validates invalid JSON and imports valid bot JSON via newbot-import',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 1200);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        CreatedBotNavigation? importedNav;
        final adapter = _FakeHttpAdapter((RequestOptions req) {
          if (req.method == 'POST' && req.path == '/api/v1/bots/import') {
            return _jsonResponse(<String, Object?>{
              'id': 'bot_imported_7',
              'name': 'Imported Bot',
            });
          }
          if (req.method == 'POST' &&
              req.path == '/api/v1/bots/bot_imported_7/conversations') {
            return _jsonResponse(<String, Object?>{
              'id': 'conv_imp_1',
              'bot_id': 'bot_imported_7',
            });
          }
          return _jsonResponse(<String, Object?>{});
        });
        final cacheDb = HugoCacheDb.inMemory();
        addTearDown(cacheDb.close);

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              hugoApiProvider.overrideWithValue(_fakeHugoApi(adapter)),
              hugoCacheDbProvider.overrideWithValue(cacheDb),
              createBotAutoLoadProvider.overrideWithValue(false),
              shellPermissionsProvider.overrideWith(
                (ref) async => _permissions(const <String>['bot:read', 'bot:write']),
              ),
            ],
            child: MaterialApp(
              theme: HugoTheme.dark(),
              home: Scaffold(
                body: CreateBotScreen(
                  onBotCreated: (CreatedBotNavigation nav) => importedNav = nav,
                ),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();

        // Invalid JSON displays validation error.
        await tester.enterText(
          find.byKey(const Key('newbot-import-input')),
          '{bad json',
        );
        await tester.ensureVisible(find.byKey(const Key('newbot-import')));
        await tester.tap(find.byKey(const Key('newbot-import')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('newbot-action-error')), findsOneWidget);
        expect(find.textContaining('Invalid JSON'), findsOneWidget);

        // Valid JSON calls POST /api/v1/bots/import and opens chat.
        await tester.enterText(
          find.byKey(const Key('newbot-import-input')),
          '{"name":"Imported Bot","approval_mode":"ask"}',
        );
        await tester.tap(find.byKey(const Key('newbot-import')));
        await tester.pumpAndSettle();
        expect(importedNav?.bot.id, equals('bot_imported_7'));
        expect(importedNav?.chatRoute, equals('/bots/bot_imported_7/c/conv_imp_1'));
      },
    );

    testWidgets(
      'FL-CREATE-BOT AC4 hides create/import mutations when viewer@acme.test lacks bot:write',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 1000);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              createBotAutoLoadProvider.overrideWithValue(false),
              shellPermissionsProvider.overrideWith(
                (ref) async => _permissions(const <String>['bot:read']),
              ),
            ],
            child: MaterialApp(
              theme: HugoTheme.dark(),
              home: const Scaffold(body: CreateBotScreen()),
            ),
          ),
        );
        await tester.pumpAndSettle();

        expect(find.byKey(const Key('newbot-readonly-banner')), findsOneWidget);
        expect(find.text('Read only'), findsWidgets);
        expect(find.byKey(const Key('newbot-import')), findsNothing);

        // Finding #10: describe input, describe send, and template rows are disabled
        // without bot:write.
        final descInput = tester.widget<HugoTextField>(
          find.byKey(const Key('newbot-describe-input')),
        );
        expect(descInput.enabled, isFalse);
        final descSend = tester.widget<HugoButton>(
          find.byKey(const Key('newbot-describe-send')),
        );
        expect(descSend.onPressed, isNull);
        expect(find.byKey(const Key('newbot-accept')), findsNothing);

        // Even with templates loaded in state, template rows do not trigger selection.
        final container = ProviderScope.containerOf(
          tester.element(find.byType(CreateBotScreen)),
        );
        container.read(createBotControllerProvider.notifier).setStateForTesting(
              CreateBotState(
                status: HugoScreenStatus.ready,
                templates: <RegistryPlugin>[
                  RegistryPlugin(
                    name: 'ops-starter',
                    description: 'Starter bot',
                    verified: true,
                  ),
                ],
              ),
            );
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const Key('newbot-template')));
        await tester.pumpAndSettle();
        expect(container.read(createBotControllerProvider).draft, isNull);
      },
    );

    testWidgets(
      'FL-CREATE-BOT AC2/AC5 mode tabs switch creation mode and real autoLoad 403/template errors recover via retry',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 1000);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });

        var failRegistry = true;
        final adapter = _FakeHttpAdapter((RequestOptions req) {
          if (req.path == '/api/v1/registry/plugins') {
            if (failRegistry) {
              return ResponseBody.fromString(
                jsonEncode(const <String, Object?>{
                  'type': 'https://hugo.dev/problems/forbidden',
                  'title': 'Forbidden',
                  'status': 403,
                  'detail': 'Registry access denied.',
                }),
                403,
                headers: <String, List<String>>{
                  Headers.contentTypeHeader: <String>['application/problem+json'],
                },
              );
            }
            return _jsonResponse(<String, Object?>{
              'items': <Map<String, Object?>>[
                <String, Object?>{
                  'name': 'recovered-template',
                  'description': 'Loaded after retry',
                  'verified': true,
                },
              ],
            });
          }
          return _jsonResponse(const <String, Object?>{});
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
              home: const Scaffold(body: CreateBotScreen()),
            ),
          ),
        );
        await tester.pumpAndSettle();

        // Finding #11: inline template error renders retry button even on Describe tab.
        expect(find.byKey(const Key('newbot-templates-error')), findsOneWidget);
        expect(find.byKey(const Key('newbot-templates-retry')), findsOneWidget);

        // Switching to Templates mode surfaces full-screen error + screen-error-retry (#11, #14).
        await tester.tap(find.byKey(const Key('newbot-mode-templates')));
        await tester.pumpAndSettle();
        expect(find.byKey(const Key('screen-state-error')), findsOneWidget);
        expect(find.byKey(const Key('screen-error-retry')), findsOneWidget);

        // Retry recovers templates cleanly.
        failRegistry = false;
        await tester.tap(find.byKey(const Key('screen-error-retry')));
        await tester.pumpAndSettle();
        expect(find.text('recovered-template'), findsOneWidget);

        // Mode tabs switch cleanly between Import and Describe.
        await tester.tap(find.byKey(const Key('newbot-mode-import')));
        await tester.pumpAndSettle();
        final container = ProviderScope.containerOf(
          tester.element(find.byType(CreateBotScreen)),
        );
        expect(
          container.read(createBotControllerProvider).mode,
          equals(CreateBotMode.importJson),
        );
      },
    );

    testWidgets(
      'FL-CREATE-BOT AC5 supports all five states (loading, empty, error, ready, offline)',
      (WidgetTester tester) async {
        await tester.pumpWidget(
          ProviderScope(
            overrides: [
              createBotAutoLoadProvider.overrideWithValue(false),
              shellPermissionsProvider.overrideWith(
                (ref) async => _permissions(const <String>['bot:read', 'bot:write']),
              ),
            ],
            child: MaterialApp(
              theme: HugoTheme.dark(),
              home: const Scaffold(body: CreateBotScreen()),
            ),
          ),
        );
        await tester.pumpAndSettle();

        final container = ProviderScope.containerOf(
          tester.element(find.byType(CreateBotScreen)),
        );
        final ctrl = container.read(createBotControllerProvider.notifier);

        for (final status in HugoScreenStatus.values) {
          ctrl.setStateForTesting(
            CreateBotState(
              status: status,
              errorMessage:
                  status == HugoScreenStatus.error ? 'Registry unavailable.' : null,
            ),
          );
          await tester.pumpAndSettle();

          expect(find.byKey(const Key('new-bot-page')), findsOneWidget);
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
          }
        }
      },
    );

    test(
      'FL-CREATE-BOT AC6 satisfies NFR constraints (no vendor SDKs, no hardcoded versions, no role checks, no raw HTTP clients, no hand-written DTOs, no cross-feature imports)',
      () {
        final dir = Directory('lib/features/create_bot');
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
          r'\b(role\s*==|role\s*!=|\.role\b|isAdmin\b|isOwner\b|isOperator\b)',
        );
        final forbiddenVersion = RegExp(r'''['"]0\.1\.0(\.\d+)?['"]''');
        final forbiddenRawHttp = RegExp(
          r'''package:http/|\bHttpClient\s*\(|\bDio\s*\(''',
        );
        final forbiddenDto = RegExp(r'factory\s+\w+\.fromJson\s*\(');
        final crossFeature = RegExp(
          r'(\.\./|package:hugo_app/features/)(login|roster|chat|bot_panel)/',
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
  });
}

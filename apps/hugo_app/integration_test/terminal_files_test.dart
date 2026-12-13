// Ticket: FL-TERMINAL-FILES
import 'dart:async';
import 'dart:convert';
import 'dart:typed_data';

import 'package:dio/dio.dart';
import 'package:flutter/widgets.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/app.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/router.dart';
import 'package:hugo_app/app/version_footer.dart';
import 'package:hugo_app/data/data.dart';
import 'package:hugo_app/features/terminal_files/controller.dart';
import 'package:hugo_app/platform/build_info.dart';

const UiBuildInfo _buildInfo = UiBuildInfo(
  version: '0.1.0.80.123456789',
  baseVersion: '0.1.0',
  build: '80',
  commit: '1234567890abcdef1234567890abcdef12345678',
  shortHash: '123456789',
  buildDate: '2026-12-12T12:00:00Z',
);

FleetReport _fleetOk() => FleetReport(
      status: 'ok',
      service: 'hugo-cloud-api',
      mode: 'live',
      checkedAt: '2026-12-12T12:00:00Z',
      version: _buildInfo.version,
      allUp: true,
      allVersionMatch: true,
      totalServices: 1,
      upServices: 1,
      matchedServices: 1,
      services: const <FleetServiceRow>[],
      runnerd: const <FleetServiceRow>[],
    );

class _FakeHttpAdapter implements HttpClientAdapter {
  _FakeHttpAdapter(this._handler);

  final ResponseBody Function(RequestOptions options) _handler;
  final List<RequestOptions> requests = <RequestOptions>[];

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<Uint8List>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    requests.add(options);
    return _handler(options);
  }

  @override
  void close({bool force = false}) {}
}

ResponseBody _json(Object body, {int statusCode = 200}) {
  return ResponseBody.fromString(
    jsonEncode(body),
    statusCode,
    headers: <String, List<String>>{
      Headers.contentTypeHeader: <String>[Headers.jsonContentType],
    },
  );
}

HugoApi _fakeApi(_FakeHttpAdapter adapter) {
  final dio = Dio(BaseOptions(baseUrl: 'https://hugo.localtest.me'))
    ..httpClientAdapter = adapter;
  return HugoApi(dio: dio);
}

class _FakeTerminalSession implements ComputerTerminalSession {
  final StreamController<String> _output = StreamController<String>.broadcast();

  @override
  Stream<String> get output => _output.stream;

  @override
  Future<void> sendCommand(String command) async {
    _output.add('\$ $command\nok\n');
  }

  @override
  Future<void> dispose() async {
    await _output.close();
  }
}

ShellPermissions _ownerPerms() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <String>[
          'computer:read',
          'computer:control',
          'computer:write',
        ],
      },
    );

void main() {
  testWidgets(
    'FL-TERMINAL-FILES integration: full HugoApp routes to /computers/:id/tools and executes command + file preview',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1280, 900));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      final tokenStore = InMemoryAuthTokenStore();
      addTearDown(tokenStore.dispose);
      await tokenStore.write(
        const AuthSessionTokens(
          accessToken: 'tok_owner_acme',
          refreshToken: 'ref_owner_acme',
          accountId: 'acct_acme',
        ),
      );

      final fakeTerminal = _FakeTerminalSession();
      final adapter = _FakeHttpAdapter((RequestOptions options) {
        if (options.method == 'GET' &&
            options.path == '/api/v1/computers/comp_1/files') {
          return _json(<String, Object?>{
            'computer_id': 'comp_1',
            'path': '.',
            'items': <Map<String, Object?>>[
              <String, Object?>{
                'name': 'report.md',
                'path': 'report.md',
                'is_dir': false,
                'size': 24,
                'mode': '0644',
                'mod_time': '2026-12-12T10:00:00Z',
              },
            ],
          });
        }
        if (options.method == 'GET' &&
            options.path == '/api/v1/computers/comp_1/files/content') {
          return _json(<String, Object?>{
            'computer_id': 'comp_1',
            'path': 'report.md',
            'content': '# Quarterly Report\nReady',
            'size': 24,
            'encoding': 'utf8',
            'eof': true,
          });
        }
        if (options.method == 'GET' &&
            options.path == '/api/v1/computers/comp_1/processes') {
          return _json(<String, Object?>{
            'computer_id': 'comp_1',
            'items': <Map<String, Object?>>[
              <String, Object?>{
                'pid': 1,
                'user': 'root',
                'state': 'S',
                'command': '/sbin/init',
              },
              <String, Object?>{
                'pid': 88,
                'user': 'hugo',
                'state': 'R',
                'command': 'python worker.py',
              },
            ],
          });
        }
        return _json(<String, Object?>{'items': <Object>[]});
      });

      await tester.pumpWidget(
        ProviderScope(
          key: UniqueKey(),
          overrides: [
            buildInfoProvider.overrideWithValue(_buildInfo),
            authTokenStoreProvider.overrideWithValue(tokenStore),
            initialRouteLocationProvider.overrideWithValue(
              '/computers/comp_1/tools',
            ),
            fleetVersionFetcherProvider.overrideWithValue(() async => _fleetOk()),
            hugoApiProvider.overrideWithValue(_fakeApi(adapter)),
            shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
            computerTerminalSessionFactoryProvider.overrideWithValue(
              (_, _) => fakeTerminal,
            ),
          ],
          child: const HugoApp(),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('computer-tools-page')), findsOneWidget);
      expect(find.byKey(const Key('screen-terminal-files')), findsOneWidget);

      await tester.enterText(
        find.descendant(
          of: find.byKey(const Key('term-input')),
          matching: find.byType(EditableText),
        ),
        'uname -a',
      );
      await tester.tap(find.byKey(const Key('term-send')));
      await tester.pumpAndSettle();
      expect(find.textContaining('uname -a'), findsOneWidget);

      await tester.tap(find.byKey(const Key('file-open')).first);
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('file-content-view')), findsOneWidget);
      expect(find.textContaining('# Quarterly Report'), findsOneWidget);
    },
  );
}

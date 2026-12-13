// Ticket: FL-TERMINAL-FILES
import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_app/app/auth_state.dart';
import 'package:hugo_app/app/logging.dart';
import 'package:hugo_app/data/data.dart';
import 'package:hugo_app/features/terminal_files/controller.dart';
import 'package:hugo_app/features/terminal_files/screen.dart';
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

class _FakeTerminalSession implements ComputerTerminalSession {
  final StreamController<String> _output = StreamController<String>.broadcast();
  final List<String> sentCommands = <String>[];

  @override
  Stream<String> get output => _output.stream;

  @override
  Future<void> sendCommand(String command) async {
    sentCommands.add(command);
    _output.add('\$ $command\ncompanion-output: ok');
  }

  @override
  Future<void> dispose() async {
    await _output.close();
  }
}

class _FakeHttpAdapter implements HttpClientAdapter {
  _FakeHttpAdapter(this.handler);

  final FutureOr<ResponseBody> Function(RequestOptions options) handler;
  final List<RequestOptions> requests = <RequestOptions>[];

  @override
  Future<ResponseBody> fetch(
    RequestOptions options,
    Stream<List<int>>? requestStream,
    Future<void>? cancelFuture,
  ) async {
    requests.add(options);
    return await handler(options);
  }

  @override
  void close({bool force = false}) {}
}

ResponseBody _jsonResponse(Object payload, {int statusCode = 200}) {
  return ResponseBody.fromString(
    jsonEncode(payload),
    statusCode,
    headers: <String, List<String>>{
      Headers.contentTypeHeader: <String>[Headers.jsonContentType],
    },
  );
}

HugoApi _buildFakeApi(_FakeHttpAdapter adapter) {
  final dio = Dio(BaseOptions(baseUrl: 'https://hugo.localtest.me'));
  dio.httpClientAdapter = adapter;
  return HugoApi(dio: dio);
}

ShellPermissions _ownerPerms() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <Map<String, String>>[
          <String, String>{'obj': 'computer', 'act': 'read'},
          <String, String>{'obj': 'computer', 'act': 'control'},
        ],
      },
    );

ShellPermissions _viewerPerms() => ShellPermissions.fromPayload(
      const <String, Object?>{
        'permissions': <Map<String, String>>[
          <String, String>{'obj': 'computer', 'act': 'read'},
        ],
      },
    );

Widget _wrapTools(List<dynamic> overrides, {String computerId = 'comp_1'}) {
  return ProviderScope(
    key: UniqueKey(),
    overrides: overrides.cast(),
    child: MaterialApp(
      theme: HugoTheme.build(mode: HugoThemeMode.dark),
      home: Scaffold(
        body: TerminalFilesScreen(
          computerId: computerId,
          animateSkeleton: false,
        ),
      ),
    ),
  );
}

void main() {
  testWidgets(
    'FL-TERMINAL-FILES AC1 streams terminal output, opens files, uploads files, and kills processes without logging raw I/O',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1280, 960));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      final logger = MemoryHugoShellLogger();
      final fakeTerminal = _FakeTerminalSession();
      final adapter = _FakeHttpAdapter((RequestOptions options) {
        if (options.method == 'GET' &&
            options.path == '/api/v1/computers/comp_1/files') {
          return _jsonResponse(<String, Object?>{
            'computer_id': 'comp_1',
            'path': '.',
            'items': <Map<String, Object?>>[
              <String, Object?>{
                'path': 'readme.txt',
                'name': 'readme.txt',
                'is_dir': false,
                'size': 27,
                'mode': '0644',
                'mod_time': '2026-12-12T10:00:00Z',
              },
            ],
          });
        }
        if (options.method == 'GET' &&
            options.path == '/api/v1/computers/comp_1/files/content') {
          return _jsonResponse(<String, Object?>{
            'computer_id': 'comp_1',
            'path': 'readme.txt',
            'encoding': 'utf8',
            'content': 'Hello from companion /home/hugo',
            'size': 31,
            'eof': true,
          });
        }
        if (options.method == 'PUT' &&
            options.path == '/api/v1/computers/comp_1/files/content') {
          final body = jsonDecode(options.data as String) as Map<String, dynamic>;
          return _jsonResponse(<String, Object?>{
            'computer_id': 'comp_1',
            'path': body['path'],
            'bytes_written': (body['content'] as String).length,
            'mode': '0644',
          });
        }
        if (options.method == 'GET' &&
            options.path == '/api/v1/computers/comp_1/processes') {
          return _jsonResponse(<String, Object?>{
            'computer_id': 'comp_1',
            'items': <Map<String, Object?>>[
              <String, Object?>{
                'pid': 1,
                'user': 'root',
                'state': 'S',
                'command': '/sbin/init',
              },
              <String, Object?>{
                'pid': 4242,
                'user': 'hugo',
                'state': 'R',
                'cpu_percent': 12.5,
                'command': 'python3 worker.py',
              },
            ],
          });
        }
        if (options.method == 'POST' &&
            options.path == '/api/v1/computers/comp_1/processes/4242/kill') {
          return _jsonResponse(<String, Object?>{
            'computer_id': 'comp_1',
            'pid': 4242,
            'signal': 'TERM',
            'killed': true,
          });
        }
        return _jsonResponse(<String, Object?>{});
      });

      await tester.pumpWidget(
        _wrapTools([
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          hugoShellLoggerProvider.overrideWithValue(logger),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          computerTerminalSessionFactoryProvider
              .overrideWithValue((_, _) => fakeTerminal),
          computerFileUploadPickerProvider.overrideWithValue(
            (_) async => const ComputerFileUploadPayload(
              path: 'uploaded.txt',
              content: 'CONFIDENTIAL_FILE_BODY',
            ),
          ),
        ]),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('screen-terminal-files')), findsOneWidget);

      // 1. Terminal input streams output and never logs raw command.
      const secretCmd = 'echo TOP_SECRET_CMD_123';
      await tester.enterText(
        find.descendant(
          of: find.byKey(const Key('term-input')),
          matching: find.byType(EditableText),
        ),
        secretCmd,
      );
      await tester.tap(find.byKey(const Key('term-send')));
      await tester.pumpAndSettle();

      expect(fakeTerminal.sentCommands, <String>[secretCmd]);
      expect(find.textContaining('companion-output: ok'), findsOneWidget);

      // 2. Open file -> displays file content.
      await tester.tap(find.byKey(const Key('file-open')).first);
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('file-content-view')), findsOneWidget);
      expect(find.textContaining('Hello from companion /home/hugo'), findsOneWidget);

      // 3. Upload file -> uploaded file appears in file list.
      await tester.tap(find.byKey(const Key('file-upload')));
      await tester.pumpAndSettle();
      expect(find.text('uploaded.txt'), findsOneWidget);

      // 4. Kill process PID 4242 -> removed from list.
      await tester.ensureVisible(find.byKey(const Key('proc-kill')).last);
      await tester.tap(find.byKey(const Key('proc-kill')).last);
      await tester.pumpAndSettle();
      expect(find.textContaining('python3 worker.py'), findsNothing);
      expect(find.byKey(const Key('proc-kill-banner')), findsOneWidget);

      // Verify neither terminal command nor file body leaked into logs.
      for (final record in logger.records) {
        final serialized = record.toJson().toString();
        expect(serialized, isNot(contains('TOP_SECRET_CMD_123')));
        expect(serialized, isNot(contains('CONFIDENTIAL_FILE_BODY')));
      }
    },
  );

  testWidgets(
    'FL-TERMINAL-FILES AC2 supports narrow tab navigation, 5 states, error retry, offline, and viewer gating',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(600, 900));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      var shouldFail = true;
      final adapter = _FakeHttpAdapter((RequestOptions options) {
        if (shouldFail) {
          shouldFail = false;
          throw DioException(
            requestOptions: options,
            response: Response<Object?>(
              requestOptions: options,
              statusCode: 403,
              data: <String, Object?>{'title': 'Forbidden', 'status': 403},
            ),
            type: DioExceptionType.badResponse,
          );
        }
        if (options.path.endsWith('/files')) {
          return _jsonResponse(<String, Object?>{
            'computer_id': 'comp_1',
            'path': '.',
            'items': <Map<String, Object?>>[
              <String, Object?>{
                'path': 'a.txt',
                'name': 'a.txt',
                'is_dir': false,
                'size': 5,
                'mode': '0644',
                'mod_time': '2026-12-12T10:00:00Z',
              },
            ],
          });
        }
        return _jsonResponse(<String, Object?>{
          'computer_id': 'comp_1',
          'items': <Map<String, Object?>>[
            <String, Object?>{
              'pid': 100,
              'user': 'hugo',
              'state': 'S',
              'command': 'sleep 60',
            },
          ],
        });
      });

      final fakeTerminal = _FakeTerminalSession();
      await tester.pumpWidget(
        _wrapTools([
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          shellPermissionsProvider.overrideWith((_) async => _viewerPerms()),
          computerTerminalSessionFactoryProvider
              .overrideWithValue((_, _) => fakeTerminal),
        ]),
      );
      expect(find.byKey(const Key('screen-state-loading')), findsOneWidget);
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-error')), findsOneWidget);

      await tester.tap(find.byKey(const Key('screen-error-retry')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);
      expect(find.byKey(const Key('tools-read-only-pill')), findsOneWidget);
      expect(find.byKey(const Key('tools-tabs')), findsOneWidget);

      // Switch to Files tab -> viewer cannot see file-upload.
      await tester.tap(find.byKey(const Key('tools-tab-files')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('file-upload')), findsNothing);

      // Switch to Processes tab -> viewer cannot see proc-kill.
      await tester.tap(find.byKey(const Key('tools-tab-processes')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('proc-kill')), findsNothing);

      // Empty state when computer is unavailable (404).
      final emptyAdapter = _FakeHttpAdapter((RequestOptions options) {
        throw DioException(
          requestOptions: options,
          response: Response<Object?>(
            requestOptions: options,
            statusCode: 404,
            data: <String, Object?>{'title': 'Not found', 'status': 404},
          ),
          type: DioExceptionType.badResponse,
        );
      });
      await tester.pumpWidget(
        _wrapTools([
          hugoApiProvider.overrideWithValue(_buildFakeApi(emptyAdapter)),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
        ]),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-empty')), findsOneWidget);

      // Offline state on 503.
      final offlineAdapter = _FakeHttpAdapter((RequestOptions options) {
        throw DioException(
          requestOptions: options,
          response: Response<Object?>(
            requestOptions: options,
            statusCode: 503,
            data: <String, Object?>{'code': 'bot_offline', 'status': 503},
          ),
          type: DioExceptionType.badResponse,
        );
      });
      await tester.pumpWidget(
        _wrapTools([
          hugoApiProvider.overrideWithValue(_buildFakeApi(offlineAdapter)),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
        ]),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-offline')), findsOneWidget);
      expect(find.byKey(const Key('offline-banner')), findsOneWidget);
    },
  );

  test(
    'FL-TERMINAL-FILES AC3 satisfies NFR-1 with zero vendor telemetry, role checks, hand-written DTOs, or cross-feature imports',
    () {
      final dir = Directory('lib/features/terminal_files');
      final files = dir
          .listSync(recursive: true)
          .whereType<File>()
          .where((f) => f.path.endsWith('.dart'))
          .toList();
      expect(files.length, greaterThanOrEqualTo(2));

      final forbiddenRole = RegExp(
        r'\b(role\s*==|role\s*!=|\.role\b|isAdmin\b|isOwner\b|isOperator\b)',
      );
      final forbiddenTelemetry = RegExp(
        r'\b(datadog|dd_trace|statsd|prometheus|firebase_analytics|sentry_flutter)\b',
        caseSensitive: false,
      );
      final forbiddenDto = RegExp(r'factory\s+\w+\.fromJson\s*\(');
      final forbiddenHttp = RegExp(r'\b(package:http/|HttpClient\s*\(|Dio\s*\()');
      final forbiddenCrossFeature = RegExp(
        r'''import\s+['"](?:package:hugo_app/features/(?!terminal_files/)|\.\./(?!\.\./|terminal_files/))''',
      );

      for (final file in files) {
        final content = file.readAsStringSync();
        expect(forbiddenRole.hasMatch(content), isFalse, reason: file.path);
        expect(forbiddenTelemetry.hasMatch(content), isFalse, reason: file.path);
        expect(forbiddenDto.hasMatch(content), isFalse, reason: file.path);
        expect(forbiddenHttp.hasMatch(content), isFalse, reason: file.path);
        expect(forbiddenCrossFeature.hasMatch(content), isFalse, reason: file.path);
      }
    },
  );
}

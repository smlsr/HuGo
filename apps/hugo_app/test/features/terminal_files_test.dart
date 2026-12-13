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

class _FakeSocketChannel implements EventSocketChannel {
  final StreamController<dynamic> incoming = StreamController<dynamic>.broadcast();
  final List<String> sent = <String>[];
  bool closed = false;

  @override
  Stream<dynamic> get stream => incoming.stream;

  @override
  void send(String data) {
    sent.add(data);
  }

  @override
  Future<void> close([int? code, String? reason]) async {
    closed = true;
    await incoming.close();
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
    'FL-TERMINAL-FILES AC1 activates term-input and streams command output without logging raw I/O',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1280, 960));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      final logger = MemoryHugoShellLogger();
      final fakeTerminal = _FakeTerminalSession();
      final adapter = _FakeHttpAdapter((RequestOptions options) {
        if (options.path.endsWith('/files')) {
          return _jsonResponse(<String, Object?>{
            'computer_id': 'comp_1',
            'path': '.',
            'items': <Object>[],
          });
        }
        return _jsonResponse(<String, Object?>{
          'computer_id': 'comp_1',
          'items': <Object>[],
        });
      });

      await tester.pumpWidget(
        _wrapTools([
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          hugoShellLoggerProvider.overrideWithValue(logger),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          computerTerminalSessionFactoryProvider
              .overrideWithValue((_, _) => fakeTerminal),
        ]),
      );
      await tester.pumpAndSettle();

      // Empty files + empty processes stays ready so terminal & upload are usable (#15)!
      expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);
      expect(find.byKey(const Key('file-upload')), findsOneWidget);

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
      for (final record in logger.records) {
        expect(record.toJson().toString(), isNot(contains('TOP_SECRET_CMD_123')));
      }
    },
  );

  testWidgets(
    'FL-TERMINAL-FILES AC2 activates file-open and shows file content without logging raw content',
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
            'content': 'CONFIDENTIAL_README_BODY',
            'size': 24,
            'eof': true,
          });
        }
        return _jsonResponse(<String, Object?>{
          'computer_id': 'comp_1',
          'items': <Object>[],
        });
      });

      await tester.pumpWidget(
        _wrapTools([
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          hugoShellLoggerProvider.overrideWithValue(logger),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          computerTerminalSessionFactoryProvider
              .overrideWithValue((_, _) => fakeTerminal),
        ]),
      );
      await tester.pumpAndSettle();

      await tester.tap(find.byKey(const Key('file-open')).first);
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('file-content-view')), findsOneWidget);
      expect(find.textContaining('CONFIDENTIAL_README_BODY'), findsOneWidget);
      for (final record in logger.records) {
        expect(
          record.toJson().toString(),
          isNot(contains('CONFIDENTIAL_README_BODY')),
        );
      }
    },
  );

  testWidgets(
    'FL-TERMINAL-FILES AC3 handles 403 error+retry, 503 offline, and 404 empty states',
    (WidgetTester tester) async {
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
            'items': <Object>[],
          });
        }
        return _jsonResponse(<String, Object?>{
          'computer_id': 'comp_1',
          'items': <Object>[],
        });
      });

      final fakeTerminal = _FakeTerminalSession();
      await tester.pumpWidget(
        _wrapTools([
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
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

      // 404 computer -> empty state.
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

      // 503 offline -> offline state + banner.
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

  testWidgets(
    'FL-TERMINAL-FILES AC4 gates file-upload, proc-kill, files-up, and file-open for viewer@acme.test',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(600, 900));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      final adapter = _FakeHttpAdapter((RequestOptions options) {
        if (options.path.endsWith('/files')) {
          return _jsonResponse(<String, Object?>{
            'computer_id': 'comp_1',
            'path': 'subdir',
            'items': <Map<String, Object?>>[
              <String, Object?>{
                'path': 'subdir/a.txt',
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
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('tools-read-only-pill')), findsOneWidget);
      expect(find.byKey(const Key('tools-tabs')), findsOneWidget);

      // Files tab: viewer has no file-upload or files-up, and tapping file-open sends no API requests (#26).
      await tester.tap(find.byKey(const Key('tools-tab-files')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('file-upload')), findsNothing);
      expect(find.byKey(const Key('files-up')), findsNothing);
      final reqCountBefore = adapter.requests.length;
      await tester.tap(find.byKey(const Key('file-open')).first);
      await tester.pumpAndSettle();
      expect(adapter.requests.length, reqCountBefore);

      // Processes tab: viewer has no proc-kill.
      await tester.tap(find.byKey(const Key('tools-tab-processes')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('proc-kill')), findsNothing);
    },
  );

  testWidgets(
    'FL-TERMINAL-FILES AC5 Verify exercises term-input, file-open, file-upload (stateful dialog), and proc-kill',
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
        ]),
      );
      await tester.pumpAndSettle();

      // 1. term-input
      await tester.enterText(
        find.descendant(
          of: find.byKey(const Key('term-input')),
          matching: find.byType(EditableText),
        ),
        'ls -la',
      );
      await tester.tap(find.byKey(const Key('term-send')));
      await tester.pumpAndSettle();
      expect(find.textContaining('companion-output: ok'), findsOneWidget);

      // 2. file-open
      await tester.tap(find.byKey(const Key('file-open')).first);
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('file-content-view')), findsOneWidget);

      // 3. file-upload via real stateful dialog (exercises _FileUploadDialog dispose #25)
      await tester.tap(find.byKey(const Key('file-upload')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('file-upload-dialog')), findsOneWidget);
      await tester.enterText(
        find.descendant(
          of: find.byKey(const Key('file-upload-name')),
          matching: find.byType(EditableText),
        ),
        'uploaded.txt',
      );
      await tester.enterText(
        find.descendant(
          of: find.byKey(const Key('file-upload-content')),
          matching: find.byType(EditableText),
        ),
        'CONFIDENTIAL_FILE_BODY',
      );
      await tester.tap(find.byKey(const Key('file-upload-confirm')));
      await tester.pumpAndSettle();
      expect(find.text('uploaded.txt'), findsOneWidget);

      // 4. proc-kill
      await tester.ensureVisible(find.byKey(const Key('proc-kill')).last);
      await tester.tap(find.byKey(const Key('proc-kill')).last);
      await tester.pumpAndSettle();
      expect(find.textContaining('python3 worker.py'), findsNothing);
      expect(find.byKey(const Key('proc-kill-banner')), findsOneWidget);

      for (final record in logger.records) {
        expect(
          record.toJson().toString(),
          isNot(contains('CONFIDENTIAL_FILE_BODY')),
        );
      }
    },
  );

  test(
    'FL-TERMINAL-FILES websocket-pty connects with clamped cols/rows, bearer auth, handles utf8/base64 output and sends input/resize/close frames',
    () async {
      final channel = _FakeSocketChannel();
      Uri? dialedUri;
      Map<String, String>? dialedHeaders;

      final tokenStore = InMemoryAuthTokenStore();
      addTearDown(tokenStore.dispose);
      await tokenStore.write(
        const AuthSessionTokens(
          accessToken: 'tok_ws_term',
          refreshToken: 'ref_ws_term',
          accountId: 'acct_acme',
        ),
      );

      final session = ApiComputerTerminalSession(
        computerId: 'comp_term_1',
        endpoint: HugoEndpoint.cloud(Uri.parse('https://hugo.localtest.me')),
        connector: (Uri uri, Map<String, String> headers) async {
          dialedUri = uri;
          dialedHeaders = headers;
          return channel;
        },
        tokenStore: tokenStore,
      );

      final chunks = <String>[];
      final sub = session.output.listen(chunks.add);
      addTearDown(sub.cancel);

      await session.open(cols: 2000, rows: 0);
      expect(dialedUri?.scheme, 'wss');
      expect(dialedUri?.path, '/api/v1/computers/comp_term_1/terminal');
      expect(dialedUri?.queryParameters['cols'], '1000');
      expect(dialedUri?.queryParameters['rows'], '1');
      expect(dialedHeaders?['Authorization'], 'Bearer tok_ws_term');

      channel.incoming.add(
        jsonEncode(<String, Object?>{'type': 'started', 'cols': 120, 'rows': 36}),
      );
      channel.incoming.add(
        jsonEncode(<String, Object?>{
          'type': 'output',
          'encoding': 'utf8',
          'data': 'hello utf8\n',
        }),
      );
      channel.incoming.add(
        jsonEncode(<String, Object?>{
          'type': 'output',
          'encoding': 'base64',
          'data': base64Encode(utf8.encode('hello b64\n')),
        }),
      );
      await Future<void>.delayed(Duration.zero);
      expect(chunks.join(), contains('hello utf8\n'));
      expect(chunks.join(), contains('hello b64\n'));

      await session.sendCommand('pwd');
      expect(
        jsonDecode(channel.sent.last),
        <String, Object?>{'type': 'input', 'data': 'pwd\n', 'encoding': 'utf8'},
      );

      session.resize(cols: 80, rows: 24);
      expect(
        jsonDecode(channel.sent.last),
        <String, Object?>{'type': 'resize', 'cols': 80, 'rows': 24},
      );

      await session.dispose();
      expect(
        jsonDecode(channel.sent.last),
        <String, Object?>{'type': 'close'},
      );
      expect(channel.closed, isTrue);
    },
  );

  test(
    'FL-TERMINAL-FILES websocket deduplicates open() and reconnects after socket error (#15)',
    () async {
      final tokenStore = InMemoryAuthTokenStore();
      addTearDown(tokenStore.dispose);
      var connectCalls = 0;
      final channels = <_FakeSocketChannel>[];
      final connectGate = Completer<void>();

      final session = ApiComputerTerminalSession(
        computerId: 'comp_dedup',
        endpoint: HugoEndpoint.cloud(Uri.parse('https://hugo.localtest.me')),
        connector: (Uri uri, Map<String, String> headers) async {
          connectCalls += 1;
          if (connectCalls == 1) {
            await connectGate.future;
          }
          final ch = _FakeSocketChannel();
          channels.add(ch);
          return ch;
        },
        tokenStore: tokenStore,
      );
      addTearDown(session.dispose);

      final f1 = session.open();
      final f2 = session.open();
      connectGate.complete();
      await Future.wait(<Future<void>>[f1, f2]);
      expect(connectCalls, 1);

      channels.first.incoming.addError(StateError('pty dropped'));
      await Future<void>.delayed(Duration.zero);
      expect(session.isConnected, isFalse);
      expect(channels.first.closed, isTrue);

      await session.open();
      expect(connectCalls, 2);
      expect(session.isConnected, isTrue);

      await channels[1].incoming.close();
      await Future<void>.delayed(Duration.zero);
      expect(session.isConnected, isFalse);
      expect(channels[1].closed, isTrue);
    },
  );

  testWidgets(
    'FL-TERMINAL-FILES preserves ready state on directory error and leading slash in navigateUp (#16)',
    (WidgetTester tester) async {
      await tester.binding.setSurfaceSize(const Size(1280, 960));
      addTearDown(() => tester.binding.setSurfaceSize(null));

      final fakeTerminal = _FakeTerminalSession();
      final requestedPaths = <String>[];
      final adapter = _FakeHttpAdapter((RequestOptions options) {
        if (options.method == 'GET' &&
            options.path == '/api/v1/computers/comp_1/files') {
          final path = options.queryParameters['path']?.toString() ?? '.';
          requestedPaths.add(path);
          if (path == '/home/hugo/secret') {
            throw DioException(
              requestOptions: options,
              response: Response<Object?>(
                requestOptions: options,
                statusCode: 403,
                data: <String, Object?>{
                  'title': 'Permission denied',
                  'detail': 'Directory unreadable',
                  'status': 403,
                },
              ),
              type: DioExceptionType.badResponse,
            );
          }
          if (path == '.' || path == '/home/hugo') {
            return _jsonResponse(<String, Object?>{
              'computer_id': 'comp_1',
              'path': '/home/hugo',
              'items': <Map<String, Object?>>[
                <String, Object?>{
                  'path': '/home/hugo/secret',
                  'name': 'secret',
                  'is_dir': true,
                  'size': 0,
                  'mode': '0700',
                  'mod_time': '2026-12-12T10:00:00Z',
                },
              ],
            });
          }
          return _jsonResponse(<String, Object?>{
            'computer_id': 'comp_1',
            'path': path,
            'items': <Object>[],
          });
        }
        return _jsonResponse(<String, Object?>{
          'computer_id': 'comp_1',
          'items': <Object>[],
        });
      });

      await tester.pumpWidget(
        _wrapTools([
          hugoApiProvider.overrideWithValue(_buildFakeApi(adapter)),
          shellPermissionsProvider.overrideWith((_) async => _ownerPerms()),
          computerTerminalSessionFactoryProvider
              .overrideWithValue((_, _) => fakeTerminal),
        ]),
      );
      await tester.pumpAndSettle();

      // Failing directory navigation keeps screen ready, preserves /home/hugo,
      // and surfaces tools-action-error.
      await tester.tap(find.byKey(const Key('file-open')).first);
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('screen-state-ready')), findsOneWidget);
      expect(find.byKey(const Key('tools-action-error')), findsOneWidget);
      expect(
        tester.widget<Text>(find.byKey(const Key('files-path-bar'))).data,
        '/home/hugo',
      );

      // navigateUp from /home/hugo -> /home -> / preserving leading slash!
      await tester.tap(find.byKey(const Key('files-up')));
      await tester.pumpAndSettle();
      expect(requestedPaths.last, '/home');
      expect(
        tester.widget<Text>(find.byKey(const Key('files-path-bar'))).data,
        '/home',
      );

      await tester.tap(find.byKey(const Key('files-up')));
      await tester.pumpAndSettle();
      expect(requestedPaths.last, '/');
      expect(
        tester.widget<Text>(find.byKey(const Key('files-path-bar'))).data,
        '/',
      );
      expect(find.byKey(const Key('files-up')), findsNothing);
    },
  );

  test(
    'FL-TERMINAL-FILES AC6 satisfies NFR-1 with zero vendor telemetry, role checks, hand-written DTOs, or cross-feature imports',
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

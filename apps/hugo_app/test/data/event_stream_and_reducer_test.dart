// Ticket: UIF-FL-DATA
import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_api/events.gen.dart';
import 'package:hugo_app/data/data.dart';

Map<String, Object?> _env(
  String type, {
  required int seq,
  required Map<String, Object?> data,
  String accountId = 'acct_acme',
  String deviceId = 'dev_atlas',
  String botId = 'bot_atlas',
  String conversationId = 'conv_1',
  String? runId = 'run_1',
  int fence = 1,
  String at = '2026-12-12T12:00:00Z',
}) {
  return <String, Object?>{
    'type': type,
    'account_id': accountId,
    'device_id': deviceId,
    'seq': seq,
    'fence': fence,
    'at': at,
    'bot_id': botId,
    'conversation_id': conversationId,
    'run_id': ?runId,
    'data': data,
  };
}

void main() {
  group('EventStreamClient auto-reconnect, cursor resume, and fan-out', () {
    test(
      'UIF-FL-DATA AC2 socket drop for 30 s reconnects with cursor resume and no missed or duplicate events in reducer',
      () async {
        // Virtual clock controlling the 30-second outage deterministically.
        var simulatedElapsed = Duration.zero;
        var dropActive = false;
        final subscribeFrames = <Map<String, dynamic>>[];

        final allEvents = <int, Map<String, Object?>>{
          1: _env(
            'run.started',
            seq: 1,
            data: <String, Object?>{
              'run_id': 'run_1',
              'status': 'running',
              'model': 'gemini-2.5-pro',
              'origin': 'user',
            },
          ),
          2: _env(
            'run.delta',
            seq: 2,
            data: <String, Object?>{
              'run_id': 'run_1',
              'status': 'running',
              'kind': 'text',
              'block_index': 0,
              'text': 'Hello ',
            },
          ),
          3: _env(
            'tool.started',
            seq: 3,
            data: <String, Object?>{
              'call_id': 'tc_1',
              'tool': 'web.fetch',
              'kind': 'net',
              'summary': 'Fetch release notes',
              'decision': 'allow',
            },
          ),
          4: _env(
            'run.delta',
            seq: 4,
            data: <String, Object?>{
              'run_id': 'run_1',
              'status': 'running',
              'kind': 'text',
              'block_index': 0,
              'text': 'world',
            },
          ),
          // Events 5..8 occur while the socket is down for 30 s.
          5: _env(
            'tool.finished',
            seq: 5,
            data: <String, Object?>{
              'call_id': 'tc_1',
              'tool': 'web.fetch',
              'kind': 'net',
              'summary': 'Fetch release notes',
              'decision': 'allow',
              'outcome': 'ok',
              'duration_ms': 140,
            },
          ),
          6: _env(
            'run.delta',
            seq: 6,
            data: <String, Object?>{
              'run_id': 'run_1',
              'status': 'running',
              'kind': 'text',
              'block_index': 0,
              'text': '!',
            },
          ),
          7: _env(
            'message.created',
            seq: 7,
            data: <String, Object?>{
              'id': 'msg_final_1',
              'conversation_id': 'conv_1',
              'role': 'assistant',
              'run_id': 'run_1',
              'blocks': <Object?>[
                <String, Object?>{'kind': 'text', 'text': 'Hello world!'},
              ],
              'created_at': '2026-12-12T12:00:35Z',
            },
          ),
          8: _env(
            'run.finished',
            seq: 8,
            data: <String, Object?>{
              'run_id': 'run_1',
              'status': 'done',
              'usage': <String, Object?>{
                'input_tokens': 120,
                'output_tokens': 45,
                'model': 'gemini-2.5-pro',
              },
              'ended_at': '2026-12-12T12:00:36Z',
            },
          ),
        };

        final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
        addTearDown(() => server.close(force: true));

        var wsConnections = 0;
        final activeSockets = <WebSocket>[];
        final firstBatchDelivered = Completer<void>();

        server.listen((req) async {
          if (req.uri.path != '/api/v1/events' ||
              !WebSocketTransformer.isUpgradeRequest(req)) {
            req.response.statusCode = HttpStatus.notFound;
            await req.response.close();
            return;
          }

          if (dropActive) {
            req.response.statusCode = HttpStatus.serviceUnavailable;
            await req.response.close();
            return;
          }

          final ws = await WebSocketTransformer.upgrade(req);
          wsConnections++;
          activeSockets.add(ws);
          final connIndex = wsConnections;

          ws.listen((raw) async {
            final frame = jsonDecode(raw as String) as Map<String, dynamic>;
            if (frame['type'] == 'subscribe') {
              subscribeFrames.add(frame);
              final since = (frame['since'] as num?)?.toInt() ?? 0;

              if (connIndex == 1) {
                // Deliver seq 1..4 then abruptly drop the socket.
                for (var seq = since + 1; seq <= 4; seq++) {
                  ws.add(jsonEncode(allEvents[seq]));
                }
                if (!firstBatchDelivered.isCompleted) {
                  firstBatchDelivered.complete();
                }
              } else {
                // Intentionally replay overlapping seq 3 & 4 before missed 5..8
                // to verify zero duplicates AND zero missed events.
                final replayStart = since >= 2 ? since - 1 : 1;
                for (var seq = replayStart; seq <= 8; seq++) {
                  ws.add(jsonEncode(allEvents[seq]));
                }
              }
            }
          });
        });

        final db = HugoCacheDb.inMemory();
        addTearDown(db.close);

        final cursorStore = EventCursorStore(db);
        final tokenStore = InMemoryAuthTokenStore(
          const AuthSessionTokens(accessToken: 'at_ws_test'),
        );
        final endpoint =
            HugoEndpoint.cloud(Uri.parse('http://127.0.0.1:${server.port}'));

        // Virtual-clock waiter: accumulates simulated outage time and lifts the
        // outage once >= 30 seconds have elapsed across backoff attempts.
        final client = EventStreamClient(
          endpoint: endpoint,
          tokenStore: tokenStore,
          cursorStore: cursorStore,
          connector: createIoEventSocketConnector(endpoint),
          reconnectPolicy: const ReconnectPolicy(
            initialDelay: Duration(seconds: 2),
            maxDelay: Duration(seconds: 10),
            multiplier: 2.0,
          ),
          waitForReconnect: (delay, cancelSignal) async {
            simulatedElapsed += delay;
            if (dropActive && simulatedElapsed >= const Duration(seconds: 30)) {
              dropActive = false;
            }
            await Future<void>.delayed(Duration.zero);
            return true;
          },
          onCacheSync: (event) => syncEventToCacheDb(db, event),
        );
        addTearDown(client.dispose);

        var reducerState = RunStreamState.initial('conv_1');
        final receivedSeqs = <int>[];
        final doneAll = Completer<void>();

        final sub = client
            .subscribe(const EventSubscriptionScope.conversation('conv_1'))
            .listen((event) {
          receivedSeqs.add(event.seq);
          reducerState = reducerState.reduce(event);
          if (event is RunFinishedEvent && !doneAll.isCompleted) {
            doneAll.complete();
          }
        });
        addTearDown(sub.cancel);

        // Wait until seq 1..4 are processed by the reducer, then drop socket for 30 s.
        await firstBatchDelivered.future.timeout(const Duration(seconds: 5));
        for (var i = 0; i < 100 && receivedSeqs.length < 4; i++) {
          await Future<void>.delayed(const Duration(milliseconds: 5));
        }
        expect(receivedSeqs, <int>[1, 2, 3, 4]);
        expect(reducerState.runs['run_1']?.streamingText, 'Hello world');

        dropActive = true;
        for (final ws in activeSockets) {
          await ws.close(WebSocketStatus.goingAway, 'simulated 30s outage');
        }

        // Wait for reconnect + replay + run.finished.
        await doneAll.future.timeout(const Duration(seconds: 5));

        expect(simulatedElapsed, greaterThanOrEqualTo(const Duration(seconds: 30)));
        expect(wsConnections, 2);
        expect(subscribeFrames.length, 2);
        expect(subscribeFrames[0]['since'], 0);
        expect(subscribeFrames[1]['since'], 4);

        // Exact 1..8 sequence delivered with zero missed and zero duplicates.
        expect(receivedSeqs, <int>[1, 2, 3, 4, 5, 6, 7, 8]);
        expect(reducerState.appliedEventCount, 8);
        expect(reducerState.lastSeqByDevice['dev_atlas'], 8);
        expect(reducerState.runs['run_1']?.status, 'done');
        expect(reducerState.runs['run_1']?.streamingText, 'Hello world!');
        expect(reducerState.runs['run_1']?.usage?.outputTokens, 45);
        expect(reducerState.toolActivities.length, 1);
        expect(reducerState.toolActivities['tc_1']?.outcome, 'ok');
        expect(reducerState.toolActivities['tc_1']?.durationMs, 140);
        expect(reducerState.messages.length, 1);
        expect(reducerState.messages.single.id, 'msg_final_1');
        expect(reducerState.messages.single.plainText, 'Hello world!');

        // Drift cache also captured message + cursor >= 8.
        await Future<void>.delayed(const Duration(milliseconds: 25));
        expect(await db.getMaxSeqForStream('conversation:conv_1'), 8);
        final cached = await db.listMessages(
          accountId: 'acct_acme',
          conversationId: 'conv_1',
        );
        expect(cached.map((m) => m.id), <String>['msg_final_1']);
      },
    );

    test('shares one WebSocket across multiple Riverpod providers and keeps socket open on server error/unknown frames', () async {
      final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
      addTearDown(() => server.close(force: true));

      var connectionCount = 0;
      final receivedFrames = <Map<String, dynamic>>[];

      server.listen((req) async {
        if (!WebSocketTransformer.isUpgradeRequest(req)) {
          req.response.statusCode = HttpStatus.notFound;
          await req.response.close();
          return;
        }
        connectionCount++;
        final ws = await WebSocketTransformer.upgrade(req);
        ws.listen((raw) {
          final frame = jsonDecode(raw as String) as Map<String, dynamic>;
          receivedFrames.add(frame);
          if (frame['type'] == 'subscribe' && frame['bot_id'] == 'bot_atlas') {
            // Send error frame + unknown event type + valid domain event.
            ws.add(
              jsonEncode(<String, Object?>{
                'type': 'error',
                'code': 'not_found',
                'message': 'unknown scope ignored',
              }),
            );
            ws.add(
              jsonEncode(<String, Object?>{
                'type': 'future.unknown_event',
                'account_id': 'acct_acme',
                'device_id': 'dev_1',
                'seq': 99,
                'fence': 1,
                'at': '2026-12-12T12:00:00Z',
                'data': <String, Object?>{},
              }),
            );
            ws.add(
              jsonEncode(
                _env(
                  'bot.presence',
                  seq: 1,
                  botId: 'bot_atlas',
                  conversationId: '',
                  runId: null,
                  data: <String, Object?>{
                    'bot_id': 'bot_atlas',
                    'online': true,
                    'state': 'working',
                  },
                ),
              ),
            );
          }
          if (frame['type'] == 'subscribe' &&
              frame['conversation_id'] == 'conv_1') {
            ws.add(
              jsonEncode(
                _env(
                  'run.started',
                  seq: 2,
                  botId: 'bot_atlas',
                  conversationId: 'conv_1',
                  data: <String, Object?>{
                    'run_id': 'run_fanout',
                    'status': 'running',
                  },
                ),
              ),
            );
          }
        });
      });

      final db = HugoCacheDb.inMemory();
      addTearDown(db.close);
      final container = ProviderContainer(
        overrides: [
          hugoCacheDbProvider.overrideWithValue(db),
        ],
      );
      addTearDown(container.dispose);

      container.read(hugoEndpointProvider.notifier).setEndpoint(
            HugoEndpoint.cloud(Uri.parse('http://127.0.0.1:${server.port}')),
          );

      final client = container.read(eventStreamClientProvider);
      final errors = <EventStreamServerError>[];
      final errSub = client.serverErrors.listen(errors.add);
      addTearDown(errSub.cancel);

      final botGotEvent = Completer<HugoEvent>();
      final runGotEvent = Completer<HugoEvent>();

      final sub1 = container.listen(botEventsProvider('bot_atlas'), (_, next) {
        next.whenData((event) {
          if (event is BotPresenceEvent && !botGotEvent.isCompleted) {
            botGotEvent.complete(event);
          }
        });
      });
      final sub2 = container.listen(runEventsProvider('conv_1'), (_, next) {
        next.whenData((event) {
          if (event is RunStartedEvent && !runGotEvent.isCompleted) {
            runGotEvent.complete(event);
          }
        });
      });

      final presence = await botGotEvent.future.timeout(const Duration(seconds: 5));
      final runStart = await runGotEvent.future.timeout(const Duration(seconds: 5));

      expect(presence, isA<BotPresenceEvent>());
      expect(runStart, isA<RunStartedEvent>());
      expect(connectionCount, 1);
      expect(client.connectionCount, 1);
      expect(errors, hasLength(1));
      expect(errors.single.code, 'not_found');

      sub1.close();
      sub2.close();
      await Future<void>.delayed(const Duration(milliseconds: 50));
      expect(
        receivedFrames.any((f) => f['type'] == 'unsubscribe'),
        isTrue,
      );
    });

    test('hydrates persisted Drift cursor after client restart and drops stale replays', () async {
      final db = HugoCacheDb.inMemory();
      addTearDown(db.close);
      await db.advanceCursor(
        streamKey: 'conversation:conv_restart',
        accountId: 'acct_acme',
        deviceId: 'dev_1',
        seq: 10,
        fence: 1,
      );

      final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
      addTearDown(() => server.close(force: true));

      int? receivedSince;
      server.listen((req) async {
        final ws = await WebSocketTransformer.upgrade(req);
        ws.listen((raw) {
          final frame = jsonDecode(raw as String) as Map<String, dynamic>;
          if (frame['type'] == 'subscribe') {
            receivedSince = (frame['since'] as num).toInt();
            // Replay seq 10 (already persisted) then fresh seq 11.
            ws.add(
              jsonEncode(
                _env(
                  'run.delta',
                  seq: 10,
                  deviceId: 'dev_1',
                  conversationId: 'conv_restart',
                  data: <String, Object?>{
                    'run_id': 'run_r',
                    'status': 'running',
                    'kind': 'text',
                    'text': 'DUPLICATE',
                  },
                ),
              ),
            );
            ws.add(
              jsonEncode(
                _env(
                  'run.delta',
                  seq: 11,
                  deviceId: 'dev_1',
                  conversationId: 'conv_restart',
                  data: <String, Object?>{
                    'run_id': 'run_r',
                    'status': 'running',
                    'kind': 'text',
                    'text': 'FRESH',
                  },
                ),
              ),
            );
          }
        });
      });

      final endpoint =
          HugoEndpoint.cloud(Uri.parse('http://127.0.0.1:${server.port}'));
      final client = EventStreamClient(
        endpoint: endpoint,
        tokenStore: InMemoryAuthTokenStore(),
        cursorStore: EventCursorStore(db),
        connector: createIoEventSocketConnector(endpoint),
      );
      addTearDown(client.dispose);

      final firstEvent = await client
          .subscribe(const EventSubscriptionScope.conversation('conv_restart'))
          .first
          .timeout(const Duration(seconds: 5));

      expect(receivedSince, 10);
      expect(firstEvent.seq, 11);
      expect((firstEvent as RunDeltaEvent).data.text, 'FRESH');
    });
  });

  group('RunStreamState pure reducer', () {
    test('reduces full run lifecycle, tool args, approvals, questions, errors, fences, and dedup', () {
      var state = RunStreamState.initial('conv_1');

      final events = <HugoEvent>[
        HugoEvent.fromJson(
          _env(
            'run.started',
            seq: 1,
            fence: 2,
            data: <String, Object?>{
              'run_id': 'run_1',
              'status': 'running',
              'model': 'gemini-2.5-pro',
              'origin': 'user',
            },
          ),
        ),
        HugoEvent.fromJson(
          _env(
            'run.delta',
            seq: 2,
            fence: 2,
            data: <String, Object?>{
              'run_id': 'run_1',
              'status': 'running',
              'kind': 'tool_call_args',
              'tool_call_id': 'tc_1',
              'tool_name': 'shell.exec',
              'arguments_delta': '{"cmd":"ls ',
            },
          ),
        ),
        HugoEvent.fromJson(
          _env(
            'run.delta',
            seq: 3,
            fence: 2,
            data: <String, Object?>{
              'run_id': 'run_1',
              'status': 'running',
              'kind': 'tool_call_args',
              'tool_call_id': 'tc_1',
              'arguments_delta': '-la"}',
            },
          ),
        ),
        HugoEvent.fromJson(
          _env(
            'tool.started',
            seq: 4,
            fence: 2,
            data: <String, Object?>{
              'call_id': 'tc_1',
              'tool': 'shell.exec',
              'kind': 'shell',
              'summary': 'List workspace',
              'decision': 'ask',
              'rule_id': 'rule_shell',
            },
          ),
        ),
        HugoEvent.fromJson(
          _env(
            'approval.requested',
            seq: 5,
            fence: 2,
            data: <String, Object?>{
              'id': 'apr_1',
              'tool_call_id': 'tc_1',
              'kind': 'shell',
              'summary': 'Allow ls -la?',
            },
          ),
        ),
        HugoEvent.fromJson(
          _env(
            'approval.answered',
            seq: 6,
            fence: 2,
            data: <String, Object?>{
              'id': 'apr_1',
              'kind': 'shell',
              'summary': 'Allow ls -la?',
              'answer': 'allow_once',
              'answered_by': 'usr_owner',
            },
          ),
        ),
        HugoEvent.fromJson(
          _env(
            'question.asked',
            seq: 7,
            fence: 2,
            data: <String, Object?>{
              'id': 'q_1',
              'kind': 'choice',
              'prompt': 'Pick target env',
              'choices': <String>['dev', 'staging'],
            },
          ),
        ),
        HugoEvent.fromJson(
          _env(
            'question.answered',
            seq: 8,
            fence: 2,
            data: <String, Object?>{
              'id': 'q_1',
              'kind': 'choice',
              'answered': true,
              'selected': 'dev',
              'answered_by': 'usr_owner',
            },
          ),
        ),
        HugoEvent.fromJson(
          _env(
            'tool.finished',
            seq: 9,
            fence: 2,
            data: <String, Object?>{
              'call_id': 'tc_1',
              'tool': 'shell.exec',
              'kind': 'shell',
              'summary': 'List workspace',
              'decision': 'allow',
              'outcome': 'ok',
              'duration_ms': 42,
            },
          ),
        ),
        HugoEvent.fromJson(
          _env(
            'run.delta',
            seq: 10,
            fence: 2,
            data: <String, Object?>{
              'run_id': 'run_1',
              'status': 'running',
              'kind': 'text',
              'block_index': 0,
              'text': 'All done.',
            },
          ),
        ),
        HugoEvent.fromJson(
          _env(
            'message.created',
            seq: 11,
            fence: 2,
            data: <String, Object?>{
              'id': 'msg_1',
              'role': 'assistant',
              'blocks': <Object?>[
                <String, Object?>{'kind': 'text', 'text': 'All done.'},
              ],
            },
          ),
        ),
        HugoEvent.fromJson(
          _env(
            'run.finished',
            seq: 12,
            fence: 2,
            data: <String, Object?>{
              'run_id': 'run_1',
              'status': 'done',
              'usage': <String, Object?>{
                'input_tokens': 50,
                'output_tokens': 12,
              },
            },
          ),
        ),
      ];

      for (final e in events) {
        state = state.reduce(e);
      }

      // Re-feeding every event must be strictly idempotent (zero duplicates).
      final beforeReplay = state;
      for (final e in events) {
        state = state.reduce(e);
      }
      expect(state.appliedEventCount, beforeReplay.appliedEventCount);
      expect(state.runs['run_1']?.streamingText, 'All done.');
      expect(state.toolActivities['tc_1']?.argumentsText, '{"cmd":"ls -la"}');
      expect(state.toolActivities['tc_1']?.ruleId, 'rule_shell');
      expect(state.toolActivities['tc_1']?.outcome, 'ok');
      expect(state.approvals['apr_1']?.status, 'answered');
      expect(state.approvals['apr_1']?.answer, 'allow_once');
      expect(state.questions['q_1']?.answered, isTrue);
      expect(state.questions['q_1']?.selected, 'dev');
      expect(state.messages, hasLength(1));

      // Stale fence (fence 1 < highestFence 2) must be rejected (F5).
      final stale = HugoEvent.fromJson(
        _env(
          'run.delta',
          seq: 13,
          fence: 1,
          data: <String, Object?>{
            'run_id': 'run_1',
            'status': 'running',
            'kind': 'text',
            'text': 'STALE_SHOULD_NOT_APPEND',
          },
        ),
      );
      final afterStale = state.reduce(stale);
      expect(afterStale.appliedEventCount, state.appliedEventCount);
      expect(afterStale.runs['run_1']?.streamingText, 'All done.');

      // Event targeting another conversation must be ignored.
      final foreign = HugoEvent.fromJson(
        _env(
          'run.started',
          seq: 14,
          fence: 2,
          conversationId: 'conv_other',
          runId: 'run_other',
          data: <String, Object?>{'run_id': 'run_other', 'status': 'running'},
        ),
      );
      expect(afterStale.reduce(foreign).runs.containsKey('run_other'), isFalse);

      // Interrupt advances highestFence to expectedFence, failed/cancelled record terminal state.
      final interrupted = afterStale.reduce(
        HugoEvent.fromJson(
          _env(
            'run.interrupted',
            seq: 15,
            fence: 2,
            runId: 'run_2',
            data: <String, Object?>{
              'run_id': 'run_2',
              'status': 'interrupted',
              'expected_fence': 5,
              'reason': 'lease_moved',
            },
          ),
        ),
      );
      expect(interrupted.highestFence, 5);
      expect(interrupted.runs['run_2']?.status, 'interrupted');

      final failed = interrupted.reduce(
        HugoEvent.fromJson(
          _env(
            'run.failed',
            seq: 1,
            deviceId: 'dev_cloud',
            fence: 5,
            runId: 'run_3',
            data: <String, Object?>{
              'run_id': 'run_3',
              'status': 'failed',
              'error_code': 'model_error',
              'error_message': 'upstream timeout',
            },
          ),
        ),
      );
      expect(failed.runs['run_3']?.errorCode, 'model_error');
      expect(failed.lastSeqByDevice['dev_cloud'], 1);

      final cancelled = failed.reduce(
        HugoEvent.fromJson(
          _env(
            'run.cancelled',
            seq: 2,
            deviceId: 'dev_cloud',
            fence: 5,
            runId: 'run_4',
            data: <String, Object?>{
              'run_id': 'run_4',
              'status': 'cancelled',
              'cancelled_by': 'usr_owner',
            },
          ),
        ),
      );
      expect(cancelled.runs['run_4']?.status, 'cancelled');
      expect(cancelled.runs['run_4']?.cancelledBy, 'usr_owner');
    });
  });
}

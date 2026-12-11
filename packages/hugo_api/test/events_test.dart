import 'dart:convert';

import 'package:hugo_api/events.gen.dart';
import 'package:test/test.dart';

String _exhaustiveEventTag(HugoEvent event) => switch (event) {
      ApprovalAnsweredEvent(:final data) => 'approval.answered:${data.answer}',
      ApprovalRequestedEvent(:final data) => 'approval.requested:${data.kind}',
      AuditAppendedEvent(:final data) => 'audit.appended:${data.outcome}',
      BotActivateEvent(:final data) => 'bot.activate:${data.fence}',
      BotPresenceEvent(:final data) => 'bot.presence:${data.online}',
      ComputerBrowserRestartedEvent(:final data) =>
        'computer.browser_restarted:${data.state}',
      ComputerStateEvent(:final data) => 'computer.state:${data.state}',
      ConfigChangedEvent(:final data) => 'config.changed:${data.version}',
      ConfigConflictEvent(:final data) =>
        'config.conflict:${data.localVersion}/${data.remoteVersion}',
      DeviceRevokedEvent(:final data) => 'device.revoked:${data.deviceId}',
      FleetDriftEvent(:final data) => 'fleet.drift:${data.service}',
      LeaseGrantedEvent(:final data) => 'lease.granted:${data.fence}',
      McpReconnectNeededEvent(:final data) =>
        'mcp.reconnect.needed:${data.serverId}',
      McpServerHealthEvent(:final data) => 'mcp.server.health:${data.state}',
      MemoryChangedEvent(:final data) => 'memory.changed:${data.rev}',
      MessageCreatedEvent(:final data) => 'message.created:${data.role}',
      PluginInstalledEvent(:final data) => 'plugin.installed:${data.name}',
      PluginRevokedEvent(:final data) => 'plugin.revoked:${data.name}',
      QuestionAnsweredEvent(:final data) => 'question.answered:${data.kind}',
      QuestionAskedEvent(:final data) => 'question.asked:${data.kind}',
      RoutineFiredEvent(:final data) => 'routine.fired:${data.fireId}',
      RoutinePausedEvent(:final data) => 'routine.paused:${data.routineId}',
      RoutineRunFinishedEvent(:final data) =>
        'routine.run.finished:${data.status}',
      RunCancelledEvent(:final data) => 'run.cancelled:${data.runId}',
      RunDeltaEvent(:final data) => 'run.delta:${data.text}',
      RunFailedEvent(:final data) => 'run.failed:${data.errorCode}',
      RunFinishedEvent(:final data) =>
        'run.finished:${data.usage.inputTokens}/${data.usage.outputTokens}',
      RunInterruptedEvent(:final data) => 'run.interrupted:${data.runId}',
      RunStartedEvent(:final data) => 'run.started:${data.status}',
      SessionRevokedEvent(:final data) => 'session.revoked:${data.sessionId}',
      SigninFinishedEvent(:final data) => 'signin.finished:${data.site}',
      SigninRequestedEvent(:final data) => 'signin.requested:${data.site}',
      SkillProposedEvent(:final data) => 'skill.proposed:${data.revision}',
      SkillSavedEvent(:final data) => 'skill.saved:${data.revision}',
      TeachDraftedEvent(:final data) => 'teach.drafted:${data.sessionId}',
      TeachStartedEvent(:final data) => 'teach.started:${data.sessionId}',
      TeachStoppedEvent(:final data) => 'teach.stopped:${data.sessionId}',
      ToolFinishedEvent(:final data) => 'tool.finished:${data.outcome}',
      ToolStartedEvent(:final data) => 'tool.started:${data.tool}',
      UsageRecordedEvent(:final data) => 'usage.recorded:${data.costMicros}',
    };

void main() {
  group('HugoEvent generated Dart union', () {
    test('registers all 40 sorted AsyncAPI event types', () {
      expect(hugoEventTypes.length, equals(40));
      final sorted = List<String>.from(hugoEventTypes)..sort();
      expect(hugoEventTypes, equals(sorted));
    });

    test('round-trips typed events with nested blocks, usage, maps, and nulls', () {
      final at = DateTime.utc(2026, 12, 10, 15, 0, 0);
      final samples = <HugoEvent>[
        MessageCreatedEvent(
          accountId: '01J000000000000000000000AA',
          deviceId: '01J000000000000000000000BB',
          seq: 1,
          fence: 4,
          at: at,
          botId: '01J000000000000000000000CC',
          conversationId: '01J000000000000000000000DD',
          runId: '01J000000000000000000000EE',
          data: const MessageCreatedData(
            id: '01J00000000000000000000001',
            role: 'assistant',
            blocks: <EventMessageBlock>[
              EventMessageBlock(kind: 'text', text: 'Done.'),
              EventMessageBlock(
                kind: 'file',
                ref: 'workspace/report.csv',
                mimeType: 'text/csv',
              ),
            ],
          ),
        ),
        RunFinishedEvent(
          accountId: '01J000000000000000000000AA',
          deviceId: '01J000000000000000000000BB',
          seq: 2,
          fence: 4,
          at: at,
          data: const RunFinishedData(
            runId: '01J00000000000000000000003',
            status: 'done',
            usage: EventRunUsage(
              model: 'claude-sonnet-4-5',
              inputTokens: 1840,
              outputTokens: 412,
              costMicros: 14250,
            ),
          ),
        ),
        ApprovalRequestedEvent(
          accountId: '01J000000000000000000000AA',
          deviceId: '01J000000000000000000000BB',
          seq: 3,
          fence: 4,
          at: at,
          data: const ApprovalRequestedData(
            id: '01J00000000000000000000009',
            kind: 'send',
            summary: 'Send email to dana@example.com',
            expiresAt: null,
            detail: <String, Object?>{'recipient': 'dana@example.com'},
          ),
        ),
        FleetDriftEvent(
          accountId: '01J000000000000000000000AA',
          deviceId: '01J000000000000000000000BB',
          seq: 4,
          fence: 4,
          at: at,
          data: const FleetDriftData(
            service: 'hugo-cloud-worker',
            expectedVersion: '0.1.0.24.abcdef123',
            actualVersion: '0.1.0.23.987654321',
            versions: <String, String>{
              'hugo-cloud-api': '0.1.0.24.abcdef123',
              'hugo-cloud-worker': '0.1.0.23.987654321',
            },
          ),
        ),
      ];

      for (final sample in samples) {
        final encoded = jsonEncode(sample.toJson());
        final decoded =
            HugoEvent.fromJson(jsonDecode(encoded) as Map<String, dynamic>);
        expect(decoded.type, equals(sample.type));
        expect(decoded.toJson(), equals(sample.toJson()));
        expect(_exhaustiveEventTag(decoded), startsWith('${sample.type}:'));
      }
    });

    test('throws UnknownEventException on unregistered or empty event types', () {
      for (final badType in <String>['bogus.unknown', '', 'MESSAGE.CREATED']) {
        expect(
          () => HugoEvent.fromJson(<String, dynamic>{
            'type': badType,
            'account_id': '01J000000000000000000000AA',
            'device_id': '01J000000000000000000000BB',
            'seq': 1,
            'fence': 1,
            'at': '2026-12-10T15:00:00Z',
            'data': <String, dynamic>{},
          }),
          throwsA(
            isA<UnknownEventException>()
                .having((e) => e.eventType, 'eventType', badType),
          ),
        );
      }
    });
  });
}

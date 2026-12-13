import 'dart:convert';

import 'package:hugo_api/events.gen.dart';
import 'package:test/test.dart';

String _exhaustiveEventTag(HugoEvent event) => switch (event) {
      ApprovalAnsweredEvent(:final data) => 'approval.answered:${data.answer}',
      ApprovalRequestedEvent(:final data) => 'approval.requested:${data.kind}',
      AssignmentCompletedEvent(:final data) =>
        'assignment.completed:${data.status}',
      AssignmentCreatedEvent(:final data) =>
        'assignment.created:${data.assignmentId}',
      AssignmentUpdatedEvent(:final data) =>
        'assignment.updated:${data.status}',
      AuditAppendedEvent(:final data) => 'audit.appended:${data.outcome}',
      BoardMemberChangedEvent(:final data) =>
        'board.member.changed:${data.mode}',
      BoardPostCreatedEvent(:final data) =>
        'board.post.created:${data.delivery}',
      BoardTopicUpdatedEvent(:final data) =>
        'board.topic.updated:${data.state}',
      BotActivateEvent(:final data) => 'bot.activate:${data.fence}',
      BotPresenceEvent(:final data) => 'bot.presence:${data.online}',
      BrowserBackendFailoverEvent(:final data) =>
        'browser.backend.failover:${data.fromBackend}->${data.toBackend}',
      BrowserBackendHealthEvent(:final data) =>
        'browser.backend.health:${data.health}',
      BrowserRouteSelectedEvent(:final data) =>
        'browser.route.selected:${data.backendKind}',
      ComputerBrowserRestartedEvent(:final data) =>
        'computer.browser_restarted:${data.state}',
      ComputerStateEvent(:final data) => 'computer.state:${data.state}',
      ConfigChangedEvent(:final data) => 'config.changed:${data.version}',
      ConfigConflictEvent(:final data) =>
        'config.conflict:${data.localVersion}/${data.remoteVersion}',
      CredentialRevokedEvent(:final data) =>
        'credential.revoked:${data.credentialId}',
      CredentialRotatedEvent(:final data) =>
        'credential.rotated:${data.credentialId}',
      CredentialUsedEvent(:final data) =>
        'credential.used:${data.credentialId}',
      DeviceRevokedEvent(:final data) => 'device.revoked:${data.deviceId}',
      DmMessageCreatedEvent(:final data) =>
        'dm.message.created:${data.delivery}',
      FleetDriftEvent(:final data) => 'fleet.drift:${data.service}',
      KnowledgeApprovedEvent(:final data) =>
        'knowledge.approved:${data.entryId}:${data.rev}',
      KnowledgeProposedEvent(:final data) =>
        'knowledge.proposed:${data.entryId}:${data.rev}',
      KnowledgeUpdatedEvent(:final data) =>
        'knowledge.updated:${data.entryId}:${data.rev}',
      LeaseGrantedEvent(:final data) => 'lease.granted:${data.fence}',
      McpReconnectNeededEvent(:final data) =>
        'mcp.reconnect.needed:${data.serverId}',
      McpServerHealthEvent(:final data) => 'mcp.server.health:${data.state}',
      MemoryChangedEvent(:final data) => 'memory.changed:${data.rev}',
      MessageCreatedEvent(:final data) => 'message.created:${data.role}',
      ModelPolicyChangedEvent(:final data) =>
        'model.policy.changed:${data.lockMode}',
      ModelProfileChangedEvent(:final data) =>
        'model.profile.changed:${data.op}',
      ModelSelectionResolvedEvent(:final data) =>
        'model.selection.resolved:${data.resolvedTarget}',
      PeerGuardTrippedEvent(:final data) => 'peer.guard.tripped:${data.guard}',
      PeerRequestCreatedEvent(:final data) =>
        'peer.request.created:${data.status}',
      PeerRequestDecidedEvent(:final data) =>
        'peer.request.decided:${data.decision}',
      PluginInstalledEvent(:final data) => 'plugin.installed:${data.name}',
      PluginRevokedEvent(:final data) => 'plugin.revoked:${data.name}',
      QuestionAnsweredEvent(:final data) => 'question.answered:${data.kind}',
      QuestionAskedEvent(:final data) => 'question.asked:${data.kind}',
      ResearchBundleUpdatedEvent(:final data) =>
        'research.bundle.updated:${data.bundleId}:${data.status}',
      RoutineFiredEvent(:final data) => 'routine.fired:${data.fireId}',
      RoutinePausedEvent(:final data) => 'routine.paused:${data.routineId}',
      RoutineRunFinishedEvent(:final data) =>
        'routine.run.finished:${data.status}',
      RunCancelledEvent(:final data) => 'run.cancelled:${data.runId}',
      RunDeltaEvent(:final data) => 'run.delta:${data.kind}',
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
      SkillScriptExecutedEvent(:final data) =>
        'skill.script.executed:${data.runtime}',
      TeachDraftedEvent(:final data) => 'teach.drafted:${data.sessionId}',
      TeachStartedEvent(:final data) => 'teach.started:${data.sessionId}',
      TeachStoppedEvent(:final data) => 'teach.stopped:${data.sessionId}',
      ToolFinishedEvent(:final data) => 'tool.finished:${data.outcome}',
      ToolStartedEvent(:final data) => 'tool.started:${data.tool}',
      UsageBudgetExceededEvent(:final data) =>
        'usage.budget.exceeded:${data.budgetId}',
      UsageBudgetThresholdEvent(:final data) =>
        'usage.budget.threshold:${data.budgetId}',
      UsageReconciledEvent(:final data) => 'usage.reconciled:${data.driftBps}',
      UsageRecordedEvent(:final data) => 'usage.recorded:${data.costMicros}',
    };

void main() {
  group('HugoEvent generated Dart union', () {
    test('registers all 67 sorted AsyncAPI event types', () {
      expect(hugoEventTypes.length, equals(67));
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
                kind: 'tool_call',
                ref: 'call_01J00000000000000000000008',
              ),
              EventMessageBlock(
                kind: 'tool_result',
                ref: 'call_01J00000000000000000000008',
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
        RunFailedEvent(
          accountId: '01J000000000000000000000AA',
          deviceId: '01J000000000000000000000BB',
          seq: 3,
          fence: 4,
          at: at,
          data: const RunFailedData(
            runId: '01J00000000000000000000004',
            status: 'failed',
            errorCode: 'upstream_timeout',
            errorMessage: 'Inference gateway timed out',
            usage: null,
          ),
        ),
        ApprovalRequestedEvent(
          accountId: '01J000000000000000000000AA',
          deviceId: '01J000000000000000000000BB',
          seq: 4,
          fence: 4,
          at: at,
          data: const ApprovalRequestedData(
            id: '01J00000000000000000000009',
            kind: 'exec',
            summary: 'Run migration script in workspace',
            expiresAt: null,
            detail: <String, Object?>{
              'command': 'make migrate',
              'nested': <String, Object?>{'dry_run': false},
            },
          ),
        ),
        ComputerStateEvent(
          accountId: '01J000000000000000000000AA',
          deviceId: '01J000000000000000000000BB',
          seq: 5,
          fence: 4,
          at: at,
          data: const ComputerStateData(
            computerId: '01J00000000000000000000011',
            state: 'error',
            previousState: 'running',
            reason: 'vm_crashed',
          ),
        ),
        RoutineFiredEvent(
          accountId: '01J000000000000000000000AA',
          deviceId: '01J000000000000000000000BB',
          seq: 6,
          fence: 4,
          at: at,
          data: const RoutineFiredData(
            fireId: 'fire_1',
            routineId: '01J0000000000000000000000D',
            status: 'dispatched',
          ),
        ),
        RoutineRunFinishedEvent(
          accountId: '01J000000000000000000000AA',
          deviceId: '01J000000000000000000000BB',
          seq: 7,
          fence: 4,
          at: at,
          data: const RoutineRunFinishedData(
            fireId: 'fire_2',
            routineId: '01J0000000000000000000000D',
            status: 'skipped_late',
          ),
        ),
        RunDeltaEvent(
          accountId: '01J000000000000000000000AA',
          deviceId: '01J000000000000000000000BB',
          seq: 8,
          fence: 4,
          at: at,
          data: const RunDeltaData(
            runId: '01J00000000000000000000003',
            status: 'running',
            kind: 'text',
            text: 'Opening CRM',
            blockIndex: 0,
          ),
        ),
        RunDeltaEvent(
          accountId: '01J000000000000000000000AA',
          deviceId: '01J000000000000000000000BB',
          seq: 9,
          fence: 4,
          at: at,
          data: const RunDeltaData(
            runId: '01J00000000000000000000003',
            status: 'running',
            kind: 'tool_call_args',
            blockIndex: 1,
            toolCallId: 'call_01',
            toolName: 'browser_click',
            argumentsDelta: '{"selector":"button.export"}',
          ),
        ),
        RunDeltaEvent(
          accountId: '01J000000000000000000000AA',
          deviceId: '01J000000000000000000000BB',
          seq: 10,
          fence: 4,
          at: at,
          data: const RunDeltaData(
            runId: '01J00000000000000000000003',
            status: 'running',
            kind: 'usage',
            usage: EventRunUsage(
              model: 'claude-sonnet-4-5',
              inputTokens: 1840,
              outputTokens: 412,
              costMicros: 14250,
            ),
          ),
        ),
        FleetDriftEvent(
          accountId: '01J000000000000000000000AA',
          deviceId: '01J000000000000000000000BB',
          seq: 11,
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
        SkillScriptExecutedEvent(
          accountId: '01J000000000000000000000AA',
          deviceId: '01J000000000000000000000BB',
          seq: 12,
          fence: 4,
          at: at,
          data: const SkillScriptExecutedData(
            skillId: '01J00000000000000000000012',
            scriptPath: 'scripts/summarize.py',
            scriptSha256:
                'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855',
            runtime: 'python3',
            exitCode: 0,
            durationMs: 142,
            decision: 'allow',
            outputSha:
                '9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08',
            timedOut: false,
            truncated: false,
          ),
        ),
        BrowserRouteSelectedEvent(
          accountId: '01J000000000000000000000AA',
          deviceId: '01J000000000000000000000BB',
          seq: 13,
          fence: 4,
          at: at,
          data: const BrowserRouteSelectedData(
            botId: '01J000000000000000000000CC',
            backendKind: 'playwright-persistent-mcp',
            tier: 'tier2_local_portal',
            routingMode: 'local_only',
            ruleId: 'rule-corp-locked',
            siteOrigin: 'https://intranet.corp.acme.test',
            locked: true,
          ),
        ),
        BrowserBackendFailoverEvent(
          accountId: '01J000000000000000000000AA',
          deviceId: '01J000000000000000000000BB',
          seq: 14,
          fence: 4,
          at: at,
          data: const BrowserBackendFailoverData(
            botId: '01J000000000000000000000CC',
            fromBackend: 'browserbase-mcp',
            toBackend: 'kernel-mcp',
            reason: 'rate_limited',
            attempt: 1,
          ),
        ),
        BrowserBackendHealthEvent(
          accountId: '01J000000000000000000000AA',
          deviceId: '01J000000000000000000000BB',
          seq: 15,
          fence: 4,
          at: at,
          data: const BrowserBackendHealthData(
            backendId: '01J00000000000000000000021',
            backendKind: 'browserbase-mcp',
            health: 'degraded',
            previousHealth: 'healthy',
            latencyMs: 480,
          ),
        ),
        AssignmentCreatedEvent(
          accountId: '01J000000000000000000000AA',
          deviceId: '01J000000000000000000000BB',
          seq: 16,
          fence: 4,
          at: at,
          data: const AssignmentCreatedData(
            assignmentId: '01J00000000000000000000A01',
            rootId: '01J00000000000000000000R01',
            depth: 1,
            requesterBotId: '01J00000000000000000000B01',
            assigneeBotId: '01J00000000000000000000B02',
            mode: 'work',
            status: 'open',
            artifactCount: 1,
            origin: 'person',
            parentId: null,
            routedDeviceId: '01J00000000000000000000D02',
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

    test('decodes explicit null values for nullable optional fields cleanly', () {
      final decoded = HugoEvent.fromJson(<String, dynamic>{
        'type': 'approval.requested',
        'account_id': '01J000000000000000000000AA',
        'device_id': '01J000000000000000000000BB',
        'seq': 10,
        'fence': 4,
        'at': '2026-12-10T15:00:00Z',
        'bot_id': null,
        'conversation_id': null,
        'run_id': null,
        'data': <String, dynamic>{
          'id': '01J00000000000000000000009',
          'kind': 'change',
          'summary': 'Modify workspace file',
          'expires_at': null,
          'tool_call_id': null,
          'detail': null,
        },
      });
      expect(decoded, isA<ApprovalRequestedEvent>());
      final approval = decoded as ApprovalRequestedEvent;
      expect(approval.botId, isNull);
      expect(approval.data.kind, equals('change'));
      expect(approval.data.expiresAt, isNull);
      expect(approval.data.detail, isNull);
    });

    test('throws FormatException on malformed nested payloads', () {
      expect(
        () => HugoEvent.fromJson(<String, dynamic>{
          'type': 'message.created',
          'account_id': '01J000000000000000000000AA',
          'device_id': '01J000000000000000000000BB',
          'seq': 1,
          'fence': 1,
          'at': '2026-12-10T15:00:00Z',
          'data': <String, dynamic>{
            'id': '01J00000000000000000000001',
            'role': 'assistant',
            'blocks': <dynamic>['not-an-object'],
          },
        }),
        throwsFormatException,
      );

      expect(
        () => HugoEvent.fromJson(<String, dynamic>{
          'type': 'message.created',
          'account_id': '01J000000000000000000000AA',
          'device_id': '01J000000000000000000000BB',
          'seq': 1,
          'fence': 1,
          'at': '2026-12-10T15:00:00Z',
          'data': <String, dynamic>{
            'id': '01J00000000000000000000001',
            'role': 'assistant',
            'blocks': <dynamic>[
              <dynamic, dynamic>{1: 'non-string-key', 'kind': 'text'},
            ],
          },
        }),
        throwsFormatException,
      );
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

import 'dart:math';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:meta/meta.dart';

import '../platform/build_info.dart';

/// Structured telemetry log record emitted by the Flutter app shell
/// (`uif.uif_fl_shell`).
///
/// Only allowlisted operational fields are captured; tokens, secrets,
/// passwords, message content, and e-mail addresses are never logged.
@immutable
class HugoShellLogRecord {
  const HugoShellLogRecord({
    required this.ts,
    required this.level,
    required this.msg,
    required this.service,
    required this.version,
    required this.commit,
    required this.traceId,
    required this.spanId,
    required this.accountId,
    required this.botId,
    required this.runId,
    required this.outcome,
    this.event = eventName,
  });

  static const String eventName = 'uif.uif_fl_shell';
  static const String serviceName = 'hugo-app';

  final DateTime ts;
  final String level;
  final String msg;
  final String event;
  final String service;
  final String version;
  final String commit;
  final String traceId;
  final String spanId;
  final String accountId;
  final String botId;
  final String runId;
  final String outcome;

  Map<String, Object?> toJson() => <String, Object?>{
        'ts': ts.toUtc().toIso8601String(),
        'level': level,
        'msg': msg,
        'event': event,
        'service': service,
        'version': version,
        'commit': commit,
        'trace_id': traceId,
        'span_id': spanId,
        'account_id': accountId,
        'bot_id': botId,
        'run_id': runId,
        'outcome': outcome,
      };
}

/// Sink for structured Flutter app-shell telemetry records.
abstract interface class HugoShellLogger {
  void emit(HugoShellLogRecord record);
}

class NoopHugoShellLogger implements HugoShellLogger {
  const NoopHugoShellLogger();

  @override
  void emit(HugoShellLogRecord record) {}
}

class MemoryHugoShellLogger implements HugoShellLogger {
  final List<HugoShellLogRecord> records = <HugoShellLogRecord>[];

  @override
  void emit(HugoShellLogRecord record) {
    records.add(record);
  }

  void clear() => records.clear();
}

/// Emits structured `uif.uif_fl_shell` events stamped with compile-time
/// [UiBuildInfo] version and commit metadata.
class HugoShellEventEmitter {
  HugoShellEventEmitter({
    required this.logger,
    required this.buildInfo,
    DateTime Function()? clock,
    Random? random,
  })  : _clock = clock ?? DateTime.now,
        _random = random ?? Random.secure();

  final HugoShellLogger logger;
  final UiBuildInfo buildInfo;
  final DateTime Function() _clock;
  final Random _random;

  void info({
    required String msg,
    required String outcome,
    String accountId = '',
    String botId = '',
    String runId = '',
    String? traceId,
    String? spanId,
  }) {
    _emit(
      level: 'info',
      msg: msg,
      outcome: outcome,
      accountId: accountId,
      botId: botId,
      runId: runId,
      traceId: traceId,
      spanId: spanId,
    );
  }

  void warn({
    required String msg,
    required String outcome,
    String accountId = '',
    String botId = '',
    String runId = '',
    String? traceId,
    String? spanId,
  }) {
    _emit(
      level: 'warn',
      msg: msg,
      outcome: outcome,
      accountId: accountId,
      botId: botId,
      runId: runId,
      traceId: traceId,
      spanId: spanId,
    );
  }

  void _emit({
    required String level,
    required String msg,
    required String outcome,
    required String accountId,
    required String botId,
    required String runId,
    String? traceId,
    String? spanId,
  }) {
    logger.emit(
      HugoShellLogRecord(
        ts: _clock().toUtc(),
        level: level,
        msg: msg,
        service: HugoShellLogRecord.serviceName,
        version: buildInfo.version,
        commit: buildInfo.commit,
        traceId: (traceId != null && traceId.isNotEmpty)
            ? traceId
            : _hexId(16),
        spanId: (spanId != null && spanId.isNotEmpty) ? spanId : _hexId(8),
        accountId: accountId,
        botId: botId,
        runId: runId,
        outcome: outcome,
      ),
    );
  }

  String _hexId(int byteLength) {
    final buffer = StringBuffer();
    for (var i = 0; i < byteLength; i++) {
      buffer.write(_random.nextInt(256).toRadixString(16).padLeft(2, '0'));
    }
    return buffer.toString();
  }
}

final hugoShellLoggerProvider = Provider<HugoShellLogger>(
  (ref) => const NoopHugoShellLogger(),
);

final hugoShellEventEmitterProvider = Provider<HugoShellEventEmitter>(
  (ref) => HugoShellEventEmitter(
    logger: ref.watch(hugoShellLoggerProvider),
    buildInfo: ref.watch(buildInfoProvider),
  ),
);

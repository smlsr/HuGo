import 'dart:math';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:meta/meta.dart';

import '../platform/build_info.dart';

/// Structured log event emitted by the Flutter data layer (`uif.uif_fl_data`).
///
/// Only allowlisted operational metadata is recorded; tokens, secrets,
/// passwords, message content, and e-mail addresses are never included.
@immutable
class HugoDataLogRecord {
  const HugoDataLogRecord({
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

  static const String eventName = 'uif.uif_fl_data';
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

/// Sink for structured Flutter data-layer telemetry records.
abstract interface class HugoDataLogger {
  void emit(HugoDataLogRecord record);
}

class NoopHugoDataLogger implements HugoDataLogger {
  const NoopHugoDataLogger();

  @override
  void emit(HugoDataLogRecord record) {}
}

class MemoryHugoDataLogger implements HugoDataLogger {
  final List<HugoDataLogRecord> records = <HugoDataLogRecord>[];

  @override
  void emit(HugoDataLogRecord record) {
    records.add(record);
  }

  void clear() => records.clear();
}

/// Helper that stamps required build and trace metadata onto every
/// `uif.uif_fl_data` event without exposing sensitive payloads.
class HugoDataEventEmitter {
  HugoDataEventEmitter({
    required this.logger,
    required this.buildInfo,
    DateTime Function()? clock,
    Random? random,
  })  : _clock = clock ?? DateTime.now,
        _random = random ?? Random.secure();

  final HugoDataLogger logger;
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
      HugoDataLogRecord(
        ts: _clock().toUtc(),
        level: level,
        msg: msg,
        service: HugoDataLogRecord.serviceName,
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

final hugoDataLoggerProvider = Provider<HugoDataLogger>(
  (ref) => const NoopHugoDataLogger(),
);

final hugoDataEventEmitterProvider = Provider<HugoDataEventEmitter>(
  (ref) => HugoDataEventEmitter(
    logger: ref.watch(hugoDataLoggerProvider),
    buildInfo: ref.watch(buildInfoProvider),
  ),
);

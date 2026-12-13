import 'dart:async';
import 'dart:math';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:meta/meta.dart';

import '../../app/auth_state.dart';
import '../../app/logging.dart';
import '../../app/screen_state.dart';
import '../../data/api_provider.dart';
import '../../data/repos/repo_result.dart';
import '../../platform/build_info.dart';

/// Structured telemetry event name for `FL-ROUTINES`.
const String kRoutinesLogEvent = 'fl.fl_routines';

/// Presentation wrapper around generated [WebhookEndpoint] capturing optional
/// webhook metadata returned by `getRoutineWebhook` / `rotateRoutineWebhook`.
///
/// Reads extended fields (`url`, `secret`, `signature_header`) through the
/// generated [WebhookEndpoint.toJson] map so it compiles cleanly before and
/// after `RTN-WEBHOOK` lands while never hand-writing DTO deserializers.
@immutable
class RoutineWebhookView {
  const RoutineWebhookView({
    required this.endpoint,
    required this.url,
    this.signatureHeader = 'X-Hugo-Signature',
    this.oneTimeSecret,
  });

  final WebhookEndpoint endpoint;
  final String url;
  final String signatureHeader;
  final String? oneTimeSecret;

  String get endpointId => endpoint.id ?? '';
}

/// Parallel execution stage computed from a DAG routine's `steps`.
@immutable
class RoutineDagStage {
  const RoutineDagStage({
    required this.stageIndex,
    required this.steps,
  });

  final int stageIndex;
  final List<RoutineStep> steps;
}

const Set<String> _kSupportedPresets = <String>{
  'hourly',
  'daily',
  'weekdays',
  'weekly',
  'monthly',
  'last_day',
  'last day',
  'last-day',
};

const Map<String, int> _kMonthNames = <String, int>{
  'jan': 1,
  'feb': 2,
  'mar': 3,
  'apr': 4,
  'may': 5,
  'jun': 6,
  'jul': 7,
  'aug': 8,
  'sep': 9,
  'oct': 10,
  'nov': 11,
  'dec': 12,
};

const Map<String, int> _kDowNames = <String, int>{
  'sun': 0,
  'mon': 1,
  'tue': 2,
  'wed': 3,
  'thu': 4,
  'fri': 5,
  'sat': 6,
};

({String? tz, String expr}) _stripCronTzPrefix(String raw) {
  final trimmed = raw.trim();
  final match = RegExp(r'^(?:CRON_TZ|TZ)=([^\s]+)\s+(.+)$').firstMatch(trimmed);
  if (match == null) return (tz: null, expr: trimmed);
  return (tz: match.group(1)?.trim(), expr: match.group(2)!.trim());
}

String _resolveScheduleTimeZone(
  Map<String, Object?> spec, {
  String? cronTzPrefix,
}) {
  final tz = spec['tz']?.toString().trim();
  if (tz != null && tz.isNotEmpty) return tz;
  final timezone = spec['timezone']?.toString().trim();
  if (timezone != null && timezone.isNotEmpty) return timezone;
  if (cronTzPrefix != null && cronTzPrefix.isNotEmpty) return cronTzPrefix;
  return 'UTC';
}

/// Computes the UTC offset for [tzName] at the given wall-clock date/time.
///
/// Supports `UTC`, fixed offsets (`+05:30`, `UTC-4`, `GMT+09:00`), and common
/// IANA zones with standard US/EU/AU DST rules. Unknown zones fall back to UTC.
Duration _timeZoneOffsetForWallClock(String tzName, DateTime wallClockUtc) {
  final normalized = tzName.trim();
  if (normalized.isEmpty) return Duration.zero;
  final upper = normalized.toUpperCase();
  if (upper == 'UTC' || upper == 'ETC/UTC' || upper == 'GMT' || upper == 'Z') {
    return Duration.zero;
  }

  final fixedMatch =
      RegExp(r'^(?:UTC|GMT)?([+-])(\d{1,2})(?::?(\d{2}))?$').firstMatch(upper);
  if (fixedMatch != null) {
    final sign = fixedMatch.group(1) == '-' ? -1 : 1;
    final hours = int.tryParse(fixedMatch.group(2)!) ?? 0;
    final mins = int.tryParse(fixedMatch.group(3) ?? '0') ?? 0;
    return Duration(minutes: sign * (hours * 60 + mins));
  }

  bool isUsDst(DateTime dt) {
    if (dt.month < 3 || dt.month > 11) return false;
    if (dt.month > 3 && dt.month < 11) return true;
    // 2nd Sunday in March at 02:00 through 1st Sunday in November at 02:00.
    int nthSunday(int year, int month, int nth) {
      final first = DateTime.utc(year, month, 1);
      final firstSun = 1 + ((DateTime.sunday - first.weekday) % 7);
      return firstSun + (nth - 1) * 7;
    }

    if (dt.month == 3) {
      final startDay = nthSunday(dt.year, 3, 2);
      return dt.day > startDay || (dt.day == startDay && dt.hour >= 2);
    }
    final endDay = nthSunday(dt.year, 11, 1);
    return dt.day < endDay || (dt.day == endDay && dt.hour < 2);
  }

  bool isEuDst(DateTime dt) {
    if (dt.month < 3 || dt.month > 10) return false;
    if (dt.month > 3 && dt.month < 10) return true;
    int lastSunday(int year, int month) {
      final last = DateTime.utc(year, month + 1, 0);
      final delta = (last.weekday - DateTime.sunday) % 7;
      return last.day - delta;
    }

    if (dt.month == 3) {
      final startDay = lastSunday(dt.year, 3);
      return dt.day > startDay || (dt.day == startDay && dt.hour >= 1);
    }
    final endDay = lastSunday(dt.year, 10);
    return dt.day < endDay || (dt.day == endDay && dt.hour < 1);
  }

  switch (normalized) {
    case 'America/New_York':
    case 'US/Eastern':
      return Duration(hours: isUsDst(wallClockUtc) ? -4 : -5);
    case 'America/Chicago':
    case 'US/Central':
      return Duration(hours: isUsDst(wallClockUtc) ? -5 : -6);
    case 'America/Denver':
    case 'US/Mountain':
      return Duration(hours: isUsDst(wallClockUtc) ? -6 : -7);
    case 'America/Los_Angeles':
    case 'US/Pacific':
      return Duration(hours: isUsDst(wallClockUtc) ? -7 : -8);
    case 'America/Phoenix':
      return const Duration(hours: -7);
    case 'Europe/London':
      return Duration(hours: isEuDst(wallClockUtc) ? 1 : 0);
    case 'Europe/Berlin':
    case 'Europe/Paris':
    case 'Europe/Amsterdam':
    case 'Europe/Madrid':
      return Duration(hours: isEuDst(wallClockUtc) ? 2 : 1);
    case 'Asia/Tokyo':
      return const Duration(hours: 9);
    case 'Asia/Singapore':
    case 'Asia/Shanghai':
      return const Duration(hours: 8);
    case 'Asia/Kolkata':
      return const Duration(hours: 5, minutes: 30);
    case 'Australia/Sydney':
      // Approximate standard +10 / AEDT +11 (Oct..Apr).
      final isAuDst = wallClockUtc.month >= 10 || wallClockUtc.month <= 3;
      return Duration(hours: isAuDst ? 11 : 10);
    default:
      return Duration.zero;
  }
}

int _daysInMonth(int year, int month) => DateTime.utc(year, month + 1, 0).day;

int _intFromSpec(Object? raw, {required int fallback, required int min, required int max}) {
  if (raw == null) return fallback;
  final parsed = raw is int ? raw : int.tryParse(raw.toString().trim());
  if (parsed == null || parsed < min || parsed > max) return fallback;
  return parsed;
}

/// Validates a schedule trigger `spec` client-side because the routines API
/// currently accepts schedule specs without validating cron/preset syntax.
/// Returns an error message when invalid, or `null` when valid.
String? validateScheduleTriggerSpec(Map<String, Object?>? spec) {
  if (spec == null || spec.isEmpty) {
    return 'Schedule trigger requires a cron expression or preset.';
  }
  final preset = spec['preset']?.toString().trim().toLowerCase() ?? '';
  if (preset.isNotEmpty) {
    if (!_kSupportedPresets.contains(preset)) {
      return 'Unsupported schedule preset "$preset".';
    }
    return null;
  }
  final rawCron = spec['cron']?.toString().trim() ?? '';
  if (rawCron.isEmpty) {
    return 'Schedule trigger requires a cron expression.';
  }
  final stripped = _stripCronTzPrefix(rawCron).expr;
  if (stripped.startsWith('@')) {
    final alias = stripped.substring(1).toLowerCase();
    if (!_kSupportedPresets.contains(alias)) {
      return 'Unsupported cron macro "$stripped".';
    }
    return null;
  }
  final parts = stripped.split(RegExp(r'\s+'));
  if (parts.length != 5) {
    return 'Cron expression must have 5 fields (min hour dom month dow).';
  }
  final minutes = _parseCronField(parts[0], 0, 59);
  final hours = _parseCronField(parts[1], 0, 23);
  final doms = _parseCronField(parts[2], 1, 31);
  final months = _parseCronField(parts[3], 1, 12, names: _kMonthNames);
  final dows = _parseCronDowField(parts[4]);
  if (minutes.isEmpty ||
      hours.isEmpty ||
      doms.isEmpty ||
      months.isEmpty ||
      dows.isEmpty) {
    return 'Invalid cron expression "$rawCron".';
  }
  return null;
}

/// Computes the next [count] scheduled UTC fire times for [routine] from its
/// first `schedule` trigger (supporting both backend presets and 5-field cron
/// expressions with optional `tz`/`timezone`/`CRON_TZ=` and month/DOW names).
List<DateTime> computeNextFireTimes(
  Routine routine, {
  DateTime? now,
  int count = 3,
}) {
  final triggers = routine.triggers ?? const <RoutineTrigger>[];
  RoutineTrigger? scheduleTrigger;
  for (final trigger in triggers) {
    if (trigger.kind == RoutineTriggerKindEnum.schedule) {
      scheduleTrigger = trigger;
      break;
    }
  }
  final spec = scheduleTrigger?.spec;
  if (spec == null || spec.isEmpty) {
    return const <DateTime>[];
  }

  final rawPreset = spec['preset']?.toString().trim().toLowerCase() ?? '';
  String? effectivePreset = rawPreset.isNotEmpty ? rawPreset : null;
  final rawCron = spec['cron']?.toString().trim() ?? '';
  final stripped = _stripCronTzPrefix(rawCron);
  var cronExpr = stripped.expr;

  if (effectivePreset == null && cronExpr.startsWith('@')) {
    effectivePreset = cronExpr.substring(1).toLowerCase();
  }

  final tzName = _resolveScheduleTimeZone(spec, cronTzPrefix: stripped.tz);
  final baseUtc = (now ?? DateTime.now()).toUtc();

  // Compute starting wall-clock minute in the trigger's timezone.
  final approxStartOffset = _timeZoneOffsetForWallClock(tzName, baseUtc);
  final startLocal = baseUtc.add(approxStartOffset);
  var cursor = DateTime.utc(
    startLocal.year,
    startLocal.month,
    startLocal.day,
    startLocal.hour,
    startLocal.minute,
  ).add(const Duration(minutes: 1));

  final results = <DateTime>[];

  // Backend rule: non-empty preset wins over cron.
  if (effectivePreset != null) {
    if (!_kSupportedPresets.contains(effectivePreset)) {
      return const <DateTime>[];
    }
    final hour = _intFromSpec(spec['hour'], fallback: 0, min: 0, max: 23);
    final minute = _intFromSpec(spec['minute'], fallback: 0, min: 0, max: 59);

    if (effectivePreset == 'last_day' ||
        effectivePreset == 'last day' ||
        effectivePreset == 'last-day') {
      var year = cursor.year;
      var month = cursor.month;
      for (var i = 0; i < 60 && results.length < count; i++) {
        final lastDay = _daysInMonth(year, month);
        final wall = DateTime.utc(year, month, lastDay, hour, minute);
        final utc = wall.subtract(_timeZoneOffsetForWallClock(tzName, wall));
        if (utc.isAfter(baseUtc)) {
          results.add(utc);
        }
        month += 1;
        if (month > 12) {
          month = 1;
          year += 1;
        }
      }
      return List<DateTime>.unmodifiable(results);
    }

    switch (effectivePreset) {
      case 'hourly':
        cronExpr = '$minute * * * *';
      case 'daily':
        cronExpr = '$minute $hour * * *';
      case 'weekdays':
        cronExpr = '$minute $hour * * 1-5';
      case 'weekly':
        cronExpr = '$minute $hour * * 0';
      case 'monthly':
        cronExpr = '$minute $hour 1 * *';
      default:
        return const <DateTime>[];
    }
  }

  if (cronExpr.isEmpty) {
    return const <DateTime>[];
  }

  final parts = cronExpr.split(RegExp(r'\s+'));
  if (parts.length < 5) {
    return const <DateTime>[];
  }

  final minutes = _parseCronField(parts[0], 0, 59);
  final hours = _parseCronField(parts[1], 0, 23);
  final daysOfMonth = _parseCronField(parts[2], 1, 31);
  final months = _parseCronField(parts[3], 1, 12, names: _kMonthNames);
  final daysOfWeek = _parseCronDowField(parts[4]);

  if (minutes.isEmpty ||
      hours.isEmpty ||
      daysOfMonth.isEmpty ||
      months.isEmpty ||
      daysOfWeek.isEmpty) {
    return const <DateTime>[];
  }

  final domWildcard = parts[2].trim() == '*';
  final dowWildcard = parts[4].trim() == '*';

  // Walk up to 4 years ahead with month/day/hour jumps so annual and leap-day
  // schedules always produce 3 fire times in <1ms.
  final limit = cursor.add(const Duration(days: 366 * 4 + 32));
  while (results.length < count && cursor.isBefore(limit)) {
    if (!months.contains(cursor.month)) {
      cursor = DateTime.utc(cursor.year, cursor.month + 1, 1, 0, 0);
      continue;
    }
    final domMatches = daysOfMonth.contains(cursor.day);
    final cronDow = cursor.weekday % 7; // Sunday = 0, Monday = 1 .. Saturday = 6
    final dowMatches = daysOfWeek.contains(cronDow);
    final dayMatches = (domWildcard && dowWildcard)
        ? true
        : domWildcard
            ? dowMatches
            : dowWildcard
                ? domMatches
                : (domMatches || dowMatches);
    if (!dayMatches) {
      cursor = DateTime.utc(cursor.year, cursor.month, cursor.day + 1, 0, 0);
      continue;
    }
    if (!hours.contains(cursor.hour)) {
      cursor = DateTime.utc(
        cursor.year,
        cursor.month,
        cursor.day,
        cursor.hour + 1,
        0,
      );
      continue;
    }
    if (!minutes.contains(cursor.minute)) {
      cursor = cursor.add(const Duration(minutes: 1));
      continue;
    }
    final utcCandidate =
        cursor.subtract(_timeZoneOffsetForWallClock(tzName, cursor));
    if (utcCandidate.isAfter(baseUtc)) {
      results.add(utcCandidate);
    }
    cursor = cursor.add(const Duration(minutes: 1));
  }
  return List<DateTime>.unmodifiable(results);
}

Set<int> _parseCronDowField(String field) {
  final raw = _parseCronField(field, 0, 7, names: _kDowNames);
  final normalized = <int>{};
  for (final val in raw) {
    normalized.add(val == 7 ? 0 : val);
  }
  return normalized;
}

int? _parseCronAtom(String atom, Map<String, int>? names) {
  final lower = atom.trim().toLowerCase();
  if (lower.isEmpty) return null;
  final parsed = int.tryParse(lower);
  if (parsed != null) return parsed;
  return names?[lower];
}

Set<int> _parseCronField(
  String field,
  int min,
  int max, {
  Map<String, int>? names,
}) {
  final out = <int>{};
  for (final token in field.split(',')) {
    final trimmed = token.trim();
    if (trimmed.isEmpty) continue;
    final stepSplit = trimmed.split('/');
    if (stepSplit.length > 2) continue;
    final step = stepSplit.length == 2 ? int.tryParse(stepSplit[1]) : 1;
    if (step == null || step <= 0) continue;
    final rangePart = stepSplit[0];
    if (rangePart == '*') {
      for (var v = min; v <= max; v += step) {
        out.add(v);
      }
      continue;
    }
    final bounds = rangePart.split('-');
    if (bounds.length == 2) {
      final start = _parseCronAtom(bounds[0], names);
      final end = _parseCronAtom(bounds[1], names);
      if (start == null || end == null || start < min || end > max || start > end) {
        continue;
      }
      for (var v = start; v <= end; v += step) {
        out.add(v);
      }
    } else if (bounds.length == 1) {
      final single = _parseCronAtom(rangePart, names);
      if (single != null && single >= min && single <= max) {
        if (stepSplit.length == 2) {
          for (var v = single; v <= max; v += step) {
            out.add(v);
          }
        } else {
          out.add(single);
        }
      }
    }
  }
  return out;
}

/// Groups [steps] into topological parallel execution stages based on
/// `dependsOn`. Any cyclic or unresolved steps are appended in a final stage.
List<RoutineDagStage> computeDagStages(List<RoutineStep> steps) {
  if (steps.isEmpty) return const <RoutineDagStage>[];

  final byKey = <String, RoutineStep>{};
  final orderedKeys = <String>[];
  for (var i = 0; i < steps.length; i++) {
    final key = (steps[i].stepKey != null && steps[i].stepKey!.trim().isNotEmpty)
        ? steps[i].stepKey!.trim()
        : 'step_${i + 1}';
    if (!byKey.containsKey(key)) {
      byKey[key] = steps[i];
      orderedKeys.add(key);
    }
  }

  final remaining = List<String>.from(orderedKeys);
  final completed = <String>{};
  final stages = <RoutineDagStage>[];
  var stageIndex = 1;

  while (remaining.isNotEmpty) {
    final ready = <String>[];
    for (final key in remaining) {
      final deps = byKey[key]?.dependsOn ?? const <String>[];
      final satisfied = deps.every(
        (dep) => !byKey.containsKey(dep) || completed.contains(dep),
      );
      if (satisfied) {
        ready.add(key);
      }
    }
    if (ready.isEmpty) {
      // Break cycle deterministically so preview never infinite-loops.
      stages.add(
        RoutineDagStage(
          stageIndex: stageIndex,
          steps: remaining.map((k) => byKey[k]!).toList(growable: false),
        ),
      );
      break;
    }
    stages.add(
      RoutineDagStage(
        stageIndex: stageIndex,
        steps: ready.map((k) => byKey[k]!).toList(growable: false),
      ),
    );
    completed.addAll(ready);
    remaining.removeWhere(ready.contains);
    stageIndex += 1;
  }

  return List<RoutineDagStage>.unmodifiable(stages);
}

/// Typed feature gateway wrapping generated [BotsApi], [RoutinesApi], and
/// [HooksApi] without raw HTTP or hand-written DTOs.
abstract interface class RoutinesGateway {
  Future<List<Bot>> listBots();
  Future<List<Routine>> listRoutines(String botId);
  Future<Routine> getRoutine(String routineId);
  Future<Routine> createRoutine(
    String botId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  });
  Future<Routine> updateRoutine(
    String routineId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  });
  Future<void> deleteRoutine(String routineId, {String? idempotencyKey});
  Future<Routine> runRoutineNow(
    String routineId, {
    Map<String, Object?> body = const <String, Object?>{},
    String? idempotencyKey,
  });
  Future<List<Routine>> listRoutineRuns(String routineId);
  Future<RoutineRunStepsPage> listRoutineRunSteps(
    String routineId,
    String fireId,
  );
  Future<RoutineWebhookView> getRoutineWebhook(String routineId);
  Future<RoutineWebhookView> rotateRoutineWebhook(
    String routineId, {
    String? idempotencyKey,
  });
}

class ApiRoutinesGateway implements RoutinesGateway {
  ApiRoutinesGateway({
    required HugoApi api,
    required this.endpoint,
  })  : _botsApi = api.getBotsApi(),
        _routinesApi = api.getRoutinesApi(),
        _hooksApi = api.getHooksApi();

  final BotsApi _botsApi;
  final RoutinesApi _routinesApi;
  final HooksApi _hooksApi;
  final HugoEndpoint endpoint;

  @override
  Future<List<Bot>> listBots() async {
    try {
      final resp = await _botsApi.listBots();
      return List<Bot>.unmodifiable(resp.data?.items ?? const <Bot>[]);
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<List<Routine>> listRoutines(String botId) async {
    try {
      final resp = await _routinesApi.listRoutines(botId: botId);
      return List<Routine>.unmodifiable(resp.data?.items ?? const <Routine>[]);
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<Routine> getRoutine(String routineId) async {
    try {
      final resp = await _routinesApi.getRoutine(routineId: routineId);
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<Routine> createRoutine(
    String botId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _routinesApi.createRoutine(
        botId: botId,
        requestBody: body,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<Routine> updateRoutine(
    String routineId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _routinesApi.updateRoutine(
        routineId: routineId,
        requestBody: body,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<void> deleteRoutine(
    String routineId, {
    String? idempotencyKey,
  }) async {
    try {
      await _routinesApi.deleteRoutine(
        routineId: routineId,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<Routine> runRoutineNow(
    String routineId, {
    Map<String, Object?> body = const <String, Object?>{},
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _routinesApi.runRoutineNow(
        routineId: routineId,
        requestBody: body,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<List<Routine>> listRoutineRuns(String routineId) async {
    try {
      final resp = await _routinesApi.listRoutineRuns(routineId: routineId);
      return List<Routine>.unmodifiable(resp.data?.items ?? const <Routine>[]);
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<RoutineRunStepsPage> listRoutineRunSteps(
    String routineId,
    String fireId,
  ) async {
    try {
      final resp = await _routinesApi.listRoutineRunSteps(
        routineId: routineId,
        fireId: fireId,
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<RoutineWebhookView> getRoutineWebhook(String routineId) async {
    try {
      final resp = await _hooksApi.getRoutineWebhook(routineId: routineId);
      final endpoint = resp.data ?? WebhookEndpoint(routineId: routineId);
      return _toWebhookView(endpoint, resp);
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<RoutineWebhookView> rotateRoutineWebhook(
    String routineId, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _hooksApi.rotateRoutineWebhook(
        routineId: routineId,
        requestBody: const <String, Object?>{},
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      final endpoint = resp.data ?? WebhookEndpoint(routineId: routineId);
      return _toWebhookView(endpoint, resp, rotated: true);
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  RoutineWebhookView _toWebhookView(
    WebhookEndpoint endpoint,
    Response<WebhookEndpoint> resp, {
    bool rotated = false,
  }) {
    final json = endpoint.toJson();
    final endpointId = endpoint.id ?? '';
    final rawUrl = json['url']?.toString();
    final resolvedUrl = (rawUrl != null && rawUrl.isNotEmpty)
        ? rawUrl
        : '${this.endpoint.baseUri.origin}/api/v1/hooks/$endpointId';
    final sigHeader =
        json['signature_header']?.toString() ?? 'X-Hugo-Signature';
    final rawSecret = json['secret']?.toString();
    return RoutineWebhookView(
      endpoint: endpoint,
      url: resolvedUrl,
      signatureHeader: sigHeader,
      oneTimeSecret: (rotated && rawSecret != null && rawSecret.isNotEmpty)
          ? rawSecret
          : null,
    );
  }
}

final routinesGatewayProvider = Provider<RoutinesGateway>(
  (ref) => ApiRoutinesGateway(
    api: ref.watch(hugoApiProvider),
    endpoint: ref.watch(hugoEndpointProvider),
  ),
);

/// Immutable view state for `S11` Routines (`FL-ROUTINES`).
@immutable
class RoutinesState {
  const RoutinesState({
    this.status = HugoScreenStatus.loading,
    this.bots = const <Bot>[],
    this.selectedBotId = '',
    this.routines = const <Routine>[],
    this.selectedRoutineId,
    this.runsByRoutineId = const <String, List<Routine>>{},
    this.stepRunsByFireId = const <String, RoutineRunStepsPage>{},
    this.selectedFireId,
    this.webhooksByRoutineId = const <String, RoutineWebhookView>{},
    this.webhooksUnavailableRoutineIds = const <String>{},
    this.oneTimeSecret,
    this.oneTimeSecretRoutineId,
    this.editorOpen = false,
    this.editingRoutineId,
    this.draftName = '',
    this.draftInstruction = '',
    this.draftTriggers = const <RoutineTrigger>[],
    this.draftWorkflowMode = RoutineWorkflowModeEnum.single,
    this.draftSteps = const <RoutineStep>[],
    this.draftBriefingTemplate = '',
    this.dagPreviewOpen = false,
    this.briefingOpen = false,
    this.busyAction,
    this.feedbackMessage,
    this.errorMessage,
  });

  final HugoScreenStatus status;
  final List<Bot> bots;
  final String selectedBotId;
  final List<Routine> routines;
  final String? selectedRoutineId;
  final Map<String, List<Routine>> runsByRoutineId;
  final Map<String, RoutineRunStepsPage> stepRunsByFireId;
  final String? selectedFireId;
  final Map<String, RoutineWebhookView> webhooksByRoutineId;
  final Set<String> webhooksUnavailableRoutineIds;
  final String? oneTimeSecret;
  final String? oneTimeSecretRoutineId;
  final bool editorOpen;
  final String? editingRoutineId;
  final String draftName;
  final String draftInstruction;
  final List<RoutineTrigger> draftTriggers;
  final RoutineWorkflowModeEnum draftWorkflowMode;
  final List<RoutineStep> draftSteps;
  final String draftBriefingTemplate;
  final bool dagPreviewOpen;
  final bool briefingOpen;
  final String? busyAction;
  final String? feedbackMessage;
  final String? errorMessage;

  bool get isBusy => busyAction != null;

  Routine? get selectedRoutine {
    final id = selectedRoutineId;
    if (id == null || id.isEmpty) {
      return routines.isNotEmpty ? routines.first : null;
    }
    for (final routine in routines) {
      if (routine.id == id) return routine;
    }
    return routines.isNotEmpty ? routines.first : null;
  }

  List<Routine> get selectedRuns {
    final id = selectedRoutine?.id;
    if (id == null) return const <Routine>[];
    return runsByRoutineId[id] ?? const <Routine>[];
  }

  RoutineWebhookView? get selectedWebhook {
    final id = selectedRoutine?.id;
    if (id == null) return null;
    return webhooksByRoutineId[id];
  }

  RoutineRunStepsPage? get selectedStepRuns {
    final owned = <String>{
      for (final run in selectedRuns)
        if (run.fireId != null && run.fireId!.isNotEmpty) run.fireId!,
    };
    final fireId = selectedFireId;
    if (fireId != null &&
        owned.contains(fireId) &&
        stepRunsByFireId.containsKey(fireId)) {
      return stepRunsByFireId[fireId];
    }
    for (final run in selectedRuns) {
      final fid = run.fireId;
      if (fid != null && stepRunsByFireId.containsKey(fid)) {
        return stepRunsByFireId[fid];
      }
    }
    return null;
  }

  RoutinesState copyWith({
    HugoScreenStatus? status,
    List<Bot>? bots,
    String? selectedBotId,
    List<Routine>? routines,
    String? selectedRoutineId,
    bool clearSelectedRoutine = false,
    Map<String, List<Routine>>? runsByRoutineId,
    Map<String, RoutineRunStepsPage>? stepRunsByFireId,
    String? selectedFireId,
    bool clearSelectedFire = false,
    Map<String, RoutineWebhookView>? webhooksByRoutineId,
    Set<String>? webhooksUnavailableRoutineIds,
    String? oneTimeSecret,
    String? oneTimeSecretRoutineId,
    bool clearOneTimeSecret = false,
    bool? editorOpen,
    String? editingRoutineId,
    bool clearEditingRoutine = false,
    String? draftName,
    String? draftInstruction,
    List<RoutineTrigger>? draftTriggers,
    RoutineWorkflowModeEnum? draftWorkflowMode,
    List<RoutineStep>? draftSteps,
    String? draftBriefingTemplate,
    bool? dagPreviewOpen,
    bool? briefingOpen,
    String? busyAction,
    bool clearBusy = false,
    String? feedbackMessage,
    bool clearFeedback = false,
    String? errorMessage,
    bool clearError = false,
  }) {
    return RoutinesState(
      status: status ?? this.status,
      bots: bots ?? this.bots,
      selectedBotId: selectedBotId ?? this.selectedBotId,
      routines: routines ?? this.routines,
      selectedRoutineId: clearSelectedRoutine
          ? null
          : (selectedRoutineId ?? this.selectedRoutineId),
      runsByRoutineId: runsByRoutineId ?? this.runsByRoutineId,
      stepRunsByFireId: stepRunsByFireId ?? this.stepRunsByFireId,
      selectedFireId:
          clearSelectedFire ? null : (selectedFireId ?? this.selectedFireId),
      webhooksByRoutineId: webhooksByRoutineId ?? this.webhooksByRoutineId,
      webhooksUnavailableRoutineIds:
          webhooksUnavailableRoutineIds ?? this.webhooksUnavailableRoutineIds,
      oneTimeSecret: clearOneTimeSecret
          ? null
          : (oneTimeSecret ?? this.oneTimeSecret),
      oneTimeSecretRoutineId: clearOneTimeSecret
          ? null
          : (oneTimeSecretRoutineId ?? this.oneTimeSecretRoutineId),
      editorOpen: editorOpen ?? this.editorOpen,
      editingRoutineId: clearEditingRoutine
          ? null
          : (editingRoutineId ?? this.editingRoutineId),
      draftName: draftName ?? this.draftName,
      draftInstruction: draftInstruction ?? this.draftInstruction,
      draftTriggers: draftTriggers ?? this.draftTriggers,
      draftWorkflowMode: draftWorkflowMode ?? this.draftWorkflowMode,
      draftSteps: draftSteps ?? this.draftSteps,
      draftBriefingTemplate:
          draftBriefingTemplate ?? this.draftBriefingTemplate,
      dagPreviewOpen: dagPreviewOpen ?? this.dagPreviewOpen,
      briefingOpen: briefingOpen ?? this.briefingOpen,
      busyAction: clearBusy ? null : (busyAction ?? this.busyAction),
      feedbackMessage: clearFeedback
          ? null
          : (feedbackMessage ?? this.feedbackMessage),
      errorMessage:
          clearError ? null : (errorMessage ?? this.errorMessage),
    );
  }
}

const String _kDraftTriggerIdPrefix = 'draft_trg_';

/// Riverpod controller backing `S11` Routines (`FL-ROUTINES`).
class RoutinesController extends Notifier<RoutinesState> {
  final Random _random = Random.secure();
  int _nextDraftTriggerSeq = 0;

  RoutineTrigger _withStableDraftId(RoutineTrigger trigger) {
    if (trigger.id != null && trigger.id!.isNotEmpty) return trigger;
    _nextDraftTriggerSeq += 1;
    return trigger.copyWith(id: '$_kDraftTriggerIdPrefix$_nextDraftTriggerSeq');
  }

  Map<String, Object?> _serializeTriggerForApi(RoutineTrigger trigger) {
    final json = Map<String, Object?>.from(trigger.toJson());
    final rawId = json['id']?.toString() ?? '';
    if (rawId.isEmpty || rawId.startsWith(_kDraftTriggerIdPrefix)) {
      json.remove('id');
    }
    return json;
  }

  @override
  RoutinesState build() {
    ref.listen<ConnectivityStatus>(
      connectivityStatusProvider,
      (ConnectivityStatus? prev, ConnectivityStatus next) {
        if (!ref.mounted) return;
        if (next == ConnectivityStatus.offline &&
            (state.status == HugoScreenStatus.ready ||
                state.status == HugoScreenStatus.empty)) {
          state = state.copyWith(status: HugoScreenStatus.offline);
        } else if (next == ConnectivityStatus.online &&
            state.status == HugoScreenStatus.offline) {
          unawaited(load());
        }
      },
    );

    Future<void>.microtask(() {
      if (ref.mounted) {
        unawaited(load());
      }
    });
    return const RoutinesState(status: HugoScreenStatus.loading);
  }

  Future<void> load({String? botId}) async {
    state = state.copyWith(
      status: HugoScreenStatus.loading,
      clearError: true,
    );
    final gateway = ref.read(routinesGatewayProvider);
    final connectivity = ref.read(connectivityStatusProvider);

    try {
      final bots = await gateway.listBots();
      if (!ref.mounted) return;
      final resolvedBotId = (botId != null && botId.isNotEmpty)
          ? botId
          : (state.selectedBotId.isNotEmpty
              ? state.selectedBotId
              : (bots.isNotEmpty ? (bots.first.id ?? '') : ''));

      if (resolvedBotId.isEmpty) {
        state = state.copyWith(
          status: connectivity == ConnectivityStatus.offline
              ? HugoScreenStatus.offline
              : HugoScreenStatus.empty,
          bots: bots,
          routines: const <Routine>[],
          clearSelectedRoutine: true,
        );
        _log('routines_loaded_empty', msg: 'no bots available for routines');
        return;
      }

      final routines = await gateway.listRoutines(resolvedBotId);
      if (!ref.mounted) return;

      final selectedId = routines.isNotEmpty
          ? (routines.any((r) => r.id == state.selectedRoutineId)
              ? state.selectedRoutineId
              : routines.first.id)
          : null;

      final nextStatus = connectivity == ConnectivityStatus.offline
          ? HugoScreenStatus.offline
          : (routines.isEmpty
              ? HugoScreenStatus.empty
              : HugoScreenStatus.ready);

      state = state.copyWith(
        status: nextStatus,
        bots: bots,
        selectedBotId: resolvedBotId,
        routines: routines,
        selectedRoutineId: selectedId,
        clearSelectedRoutine: selectedId == null,
        clearSelectedFire: selectedId != state.selectedRoutineId,
      );

      _log(
        'routines_loaded',
        msg: 'routines loaded for bot',
        botId: resolvedBotId,
      );

      if (selectedId != null && selectedId.isNotEmpty) {
        await _loadRoutineDetails(selectedId);
      }
    } catch (err) {
      if (!ref.mounted) return;
      final offline = isNetworkOfflineError(err) ||
          ref.read(connectivityStatusProvider) == ConnectivityStatus.offline;
      state = state.copyWith(
        status: offline ? HugoScreenStatus.offline : HugoScreenStatus.error,
        errorMessage: _formatError(err),
      );
      _log(
        offline ? 'routines_load_offline' : 'routines_load_error',
        level: 'warn',
        msg: 'failed to load routines',
        botId: state.selectedBotId,
      );
    }
  }

  Future<void> selectBot(String botId) async {
    if (botId.isEmpty || botId == state.selectedBotId) return;
    state = state.copyWith(
      selectedBotId: botId,
      clearSelectedRoutine: true,
      clearSelectedFire: true,
      clearOneTimeSecret: true,
      briefingOpen: false,
    );
    await load(botId: botId);
  }

  Future<void> selectRoutine(String routineId) async {
    if (routineId.isEmpty) return;
    final clearSecret = state.oneTimeSecretRoutineId != routineId;
    state = state.copyWith(
      selectedRoutineId: routineId,
      clearSelectedFire: true,
      clearOneTimeSecret: clearSecret,
      briefingOpen: false,
      clearError: true,
    );
    await _loadRoutineDetails(routineId);
  }

  Future<void> _loadRoutineDetails(String routineId) async {
    final gateway = ref.read(routinesGatewayProvider);
    try {
      final runs = await gateway.listRoutineRuns(routineId);
      if (!ref.mounted) return;
      final nextRuns = Map<String, List<Routine>>.from(state.runsByRoutineId)
        ..[routineId] = runs;

      if (state.selectedRoutine?.id != routineId) {
        state = state.copyWith(runsByRoutineId: nextRuns);
        return;
      }

      String? firstFireId;
      for (final run in runs) {
        if (run.fireId != null && run.fireId!.isNotEmpty) {
          firstFireId = run.fireId;
          break;
        }
      }

      state = state.copyWith(
        runsByRoutineId: nextRuns,
        selectedFireId: firstFireId,
        clearSelectedFire: firstFireId == null,
      );

      final routine = state.routines.cast<Routine?>().firstWhere(
            (r) => r?.id == routineId,
            orElse: () => null,
          );
      final hasWebhookTrigger = routine?.triggers?.any(
            (t) => t.kind == RoutineTriggerKindEnum.webhook,
          ) ??
          false;
      if (hasWebhookTrigger) {
        try {
          final webhook = await gateway.getRoutineWebhook(routineId);
          if (!ref.mounted) return;
          final nextHooks =
              Map<String, RoutineWebhookView>.from(state.webhooksByRoutineId)
                ..[routineId] = webhook;
          final nextUnavailable =
              Set<String>.from(state.webhooksUnavailableRoutineIds)
                ..remove(routineId);
          state = state.copyWith(
            webhooksByRoutineId: nextHooks,
            webhooksUnavailableRoutineIds: nextUnavailable,
          );
        } catch (err) {
          if (!ref.mounted) return;
          if (err is HugoApiException && err.statusCode == 501) {
            final nextUnavailable =
                Set<String>.from(state.webhooksUnavailableRoutineIds)
                  ..add(routineId);
            state = state.copyWith(
              webhooksUnavailableRoutineIds: nextUnavailable,
            );
          }
        }
      }

      if (!ref.mounted || state.selectedRoutine?.id != routineId) return;
      if (firstFireId != null &&
          routine?.workflowMode == RoutineWorkflowModeEnum.dag) {
        await loadStepRuns(routineId, firstFireId);
      }
    } catch (_) {
      // Preserve routine list when run history fetch encounters a transient issue.
    }
  }

  Future<void> loadStepRuns(String routineId, String fireId) async {
    final gateway = ref.read(routinesGatewayProvider);
    try {
      final page = await gateway.listRoutineRunSteps(routineId, fireId);
      if (!ref.mounted) return;
      final nextSteps =
          Map<String, RoutineRunStepsPage>.from(state.stepRunsByFireId)
            ..[fireId] = page;
      final stillSelected = state.selectedRoutine?.id == routineId;
      state = state.copyWith(
        stepRunsByFireId: nextSteps,
        selectedFireId: stillSelected ? fireId : null,
      );
    } catch (err) {
      if (!ref.mounted) return;
      if (state.selectedRoutine?.id == routineId) {
        state = state.copyWith(errorMessage: _formatError(err));
      }
    }
  }

  void openNewEditor() {
    state = state.copyWith(
      editorOpen: true,
      clearEditingRoutine: true,
      draftName: '',
      draftInstruction: '',
      draftTriggers: <RoutineTrigger>[
        _withStableDraftId(
          RoutineTrigger(
            kind: RoutineTriggerKindEnum.schedule,
            spec: const <String, Object?>{
              'cron': '0 9 * * 1-5',
              'tz': 'America/New_York',
            },
          ),
        ),
      ],
      draftWorkflowMode: RoutineWorkflowModeEnum.single,
      draftSteps: const <RoutineStep>[],
      draftBriefingTemplate: '',
      dagPreviewOpen: false,
      clearError: true,
      clearFeedback: true,
    );
    _log('routine_editor_opened', msg: 'opened new routine editor');
  }

  void openEditEditor(Routine routine) {
    state = state.copyWith(
      editorOpen: true,
      editingRoutineId: routine.id,
      draftName: routine.name ?? '',
      draftInstruction: routine.instruction ?? '',
      draftTriggers: (routine.triggers ?? const <RoutineTrigger>[])
          .map(_withStableDraftId)
          .toList(growable: false),
      draftWorkflowMode:
          routine.workflowMode ?? RoutineWorkflowModeEnum.single,
      draftSteps: List<RoutineStep>.from(
        routine.steps ?? const <RoutineStep>[],
      ),
      draftBriefingTemplate: routine.briefingTemplate ?? '',
      dagPreviewOpen: false,
      clearError: true,
      clearFeedback: true,
    );
  }

  void closeEditor() {
    state = state.copyWith(
      editorOpen: false,
      dagPreviewOpen: false,
      clearEditingRoutine: true,
    );
  }

  void setDraftName(String value) {
    state = state.copyWith(draftName: value);
  }

  void setDraftInstruction(String value) {
    state = state.copyWith(draftInstruction: value);
  }

  void setDraftBriefingTemplate(String value) {
    state = state.copyWith(draftBriefingTemplate: value);
  }

  void addTriggerRow({
    RoutineTriggerKindEnum kind = RoutineTriggerKindEnum.schedule,
    String cron = '0 9 * * 1-5',
    String timezone = 'America/New_York',
  }) {
    final spec = kind == RoutineTriggerKindEnum.schedule
        ? <String, Object?>{'cron': cron, 'tz': timezone}
        : kind == RoutineTriggerKindEnum.webhook
            ? const <String, Object?>{'header': 'X-Hugo-Signature'}
            : const <String, Object?>{};
    final updated = List<RoutineTrigger>.from(state.draftTriggers)
      ..add(_withStableDraftId(RoutineTrigger(kind: kind, spec: spec)));
    state = state.copyWith(draftTriggers: updated);
    _log('routine_trigger_added', msg: 'added routine trigger row');
  }

  void updateTriggerKind(int index, RoutineTriggerKindEnum kind) {
    if (index < 0 || index >= state.draftTriggers.length) return;
    final updated = List<RoutineTrigger>.from(state.draftTriggers);
    final spec = kind == RoutineTriggerKindEnum.schedule
        ? const <String, Object?>{
            'cron': '0 9 * * 1-5',
            'tz': 'America/New_York',
          }
        : kind == RoutineTriggerKindEnum.webhook
            ? const <String, Object?>{'header': 'X-Hugo-Signature'}
            : const <String, Object?>{};
    updated[index] = updated[index].copyWith(kind: kind, spec: spec);
    state = state.copyWith(draftTriggers: updated);
  }

  void updateTriggerCron(int index, String cron) {
    if (index < 0 || index >= state.draftTriggers.length) return;
    final updated = List<RoutineTrigger>.from(state.draftTriggers);
    final spec = Map<String, Object?>.from(
      updated[index].spec ?? const <String, Object?>{},
    )
      ..remove('preset')
      ..remove('hour')
      ..remove('minute')
      ..['cron'] = cron;
    updated[index] = updated[index].copyWith(spec: spec);
    state = state.copyWith(draftTriggers: updated);
  }

  void removeTriggerRow(int index) {
    if (index < 0 || index >= state.draftTriggers.length) return;
    final updated = List<RoutineTrigger>.from(state.draftTriggers)
      ..removeAt(index);
    state = state.copyWith(draftTriggers: updated);
  }

  void setWorkflowMode(RoutineWorkflowModeEnum mode) {
    final steps = (mode == RoutineWorkflowModeEnum.dag &&
            state.draftSteps.isEmpty)
        ? <RoutineStep>[
            RoutineStep(
              stepKey: 'step_1',
              title: 'Gather inputs',
              stepOrder: 1,
              dependsOn: const <String>[],
              onFailure: RoutineStepOnFailureEnum.continue_,
            ),
          ]
        : state.draftSteps;
    state = state.copyWith(
      draftWorkflowMode: mode,
      draftSteps: steps,
    );
    _log(
      'routine_workflow_mode_changed',
      msg: 'switched routine workflow mode',
    );
  }

  void addDagStep({String? title, List<String> dependsOn = const <String>[]}) {
    final existingKeys = <String>{};
    var maxNum = state.draftSteps.length;
    for (final step in state.draftSteps) {
      final rawKey = step.stepKey?.trim();
      if (rawKey != null && rawKey.isNotEmpty) {
        existingKeys.add(rawKey);
        final match = RegExp(r'^step_(\d+)$').firstMatch(rawKey);
        if (match != null) {
          final parsed = int.tryParse(match.group(1)!);
          if (parsed != null && parsed > maxNum) {
            maxNum = parsed;
          }
        }
      }
    }
    var nextNum = maxNum + 1;
    while (existingKeys.contains('step_$nextNum')) {
      nextNum += 1;
    }
    final key = 'step_$nextNum';
    final updated = List<RoutineStep>.from(state.draftSteps)
      ..add(
        RoutineStep(
          stepKey: key,
          title: (title != null && title.trim().isNotEmpty)
              ? title.trim()
              : 'Step $nextNum',
          stepOrder: state.draftSteps.length + 1,
          dependsOn: List<String>.unmodifiable(dependsOn),
          onFailure: RoutineStepOnFailureEnum.continue_,
        ),
      );
    state = state.copyWith(
      draftWorkflowMode: RoutineWorkflowModeEnum.dag,
      draftSteps: updated,
    );
    _log('routine_dag_step_added', msg: 'added DAG step to draft routine');
  }

  void setStepDependencies(String stepKey, List<String> dependsOn) {
    final updated = state.draftSteps.map((step) {
      if (step.stepKey != stepKey) return step;
      return step.copyWith(
        dependsOn: List<String>.unmodifiable(
          dependsOn.where((d) => d != stepKey && d.trim().isNotEmpty),
        ),
      );
    }).toList(growable: false);
    state = state.copyWith(draftSteps: updated);
    _log(
      'routine_dag_dependencies_updated',
      msg: 'updated DAG step dependencies',
    );
  }

  void updateStepTitle(String stepKey, String title) {
    final updated = state.draftSteps.map((step) {
      if (step.stepKey != stepKey) return step;
      return step.copyWith(title: title);
    }).toList(growable: false);
    state = state.copyWith(draftSteps: updated);
  }

  void toggleDagPreview() {
    state = state.copyWith(dagPreviewOpen: !state.dagPreviewOpen);
  }

  Future<void> openConsolidatedBriefing() async {
    final routine = state.selectedRoutine;
    if (routine == null || routine.id == null) return;
    state = state.copyWith(briefingOpen: true, clearError: true);

    final ownedFireIds = <String>{
      for (final run in state.selectedRuns)
        if (run.fireId != null && run.fireId!.isNotEmpty) run.fireId!,
    };
    String? fireId =
        ownedFireIds.contains(state.selectedFireId) ? state.selectedFireId : null;
    if (fireId == null || fireId.isEmpty) {
      for (final run in state.selectedRuns) {
        if (run.fireId != null && run.fireId!.isNotEmpty) {
          fireId = run.fireId;
          break;
        }
      }
    }
    if (fireId != null &&
        fireId.isNotEmpty &&
        !state.stepRunsByFireId.containsKey(fireId)) {
      await loadStepRuns(routine.id!, fireId);
    }
    _log(
      'routine_briefing_opened',
      msg: 'opened consolidated DAG briefing',
      botId: routine.botId ?? state.selectedBotId,
    );
  }

  void closeBriefing() {
    state = state.copyWith(briefingOpen: false);
  }

  Future<void> saveDraft() async {
    if (state.isBusy) return;
    final name = state.draftName.trim();
    if (name.isEmpty) {
      state = state.copyWith(errorMessage: 'Routine name is required.');
      return;
    }
    final botId = state.selectedBotId.isNotEmpty
        ? state.selectedBotId
        : (state.bots.isNotEmpty ? (state.bots.first.id ?? '') : '');
    if (botId.isEmpty) {
      state = state.copyWith(errorMessage: 'Select a bot before saving.');
      return;
    }

    for (final trigger in state.draftTriggers) {
      if (trigger.kind == RoutineTriggerKindEnum.schedule) {
        final specError = validateScheduleTriggerSpec(trigger.spec);
        if (specError != null) {
          state = state.copyWith(errorMessage: specError);
          return;
        }
      }
    }

    state = state.copyWith(
      busyAction: 'save',
      clearError: true,
      clearFeedback: true,
    );

    final editingId = state.editingRoutineId;
    final isEditing = editingId != null && editingId.isNotEmpty;
    final existing = isEditing
        ? state.routines.cast<Routine?>().firstWhere(
              (r) => r?.id == editingId,
              orElse: () => null,
            )
        : null;

    final body = <String, Object?>{
      'name': name,
      'instruction': state.draftInstruction.trim(),
      if (!isEditing) 'enabled': true,
      if (isEditing && existing?.version != null) ...<String, Object?>{
        'version': existing!.version,
        'base_version': existing.version,
      },
      'workflow_mode': state.draftWorkflowMode.value,
      'triggers': state.draftTriggers.map(_serializeTriggerForApi).toList(),
      if (state.draftWorkflowMode == RoutineWorkflowModeEnum.dag) ...<String, Object?>{
        'steps': state.draftSteps.map((s) => s.toJson()).toList(),
        'briefing_template': state.draftBriefingTemplate.trim(),
      },
    };

    try {
      final gateway = ref.read(routinesGatewayProvider);
      final Routine saved;
      if (isEditing) {
        saved = await gateway.updateRoutine(
          editingId,
          body,
          idempotencyKey: resolveIdempotencyKey(null),
        );
      } else {
        saved = await gateway.createRoutine(
          botId,
          body,
          idempotencyKey: resolveIdempotencyKey(null),
        );
      }
      if (!ref.mounted) return;

      final updatedList = <Routine>[];
      var replaced = false;
      for (final existing in state.routines) {
        if (existing.id == saved.id) {
          updatedList.add(saved);
          replaced = true;
        } else {
          updatedList.add(existing);
        }
      }
      if (!replaced) {
        updatedList.insert(0, saved);
      }

      state = state.copyWith(
        status: HugoScreenStatus.ready,
        routines: List<Routine>.unmodifiable(updatedList),
        selectedRoutineId: saved.id,
        clearSelectedFire: state.selectedRoutine?.id != saved.id,
        editorOpen: false,
        dagPreviewOpen: false,
        clearEditingRoutine: true,
        clearBusy: true,
        feedbackMessage: 'Routine "${saved.name ?? name}" saved.',
      );
      _log(
        'routine_saved',
        msg: 'routine saved',
        botId: botId,
      );
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        clearBusy: true,
        errorMessage: _formatError(err),
      );
      _log(
        'routine_save_failed',
        level: 'warn',
        msg: 'failed to save routine',
        botId: botId,
      );
    }
  }

  Future<void> togglePause(Routine routine) async {
    if (state.isBusy || routine.id == null) return;
    final nextEnabled = !(routine.enabled ?? true);
    state = state.copyWith(
      busyAction: 'pause:${routine.id}',
      clearError: true,
      clearFeedback: true,
    );
    try {
      final gateway = ref.read(routinesGatewayProvider);
      final updated = await gateway.updateRoutine(
        routine.id!,
        <String, Object?>{
          'enabled': nextEnabled,
          if (routine.version != null) 'version': routine.version,
        },
        idempotencyKey: resolveIdempotencyKey(null),
      );
      if (!ref.mounted) return;
      final nextList = state.routines
          .map((r) => r.id == updated.id ? updated : r)
          .toList(growable: false);
      state = state.copyWith(
        routines: nextList,
        clearBusy: true,
        feedbackMessage: nextEnabled
            ? 'Routine resumed (Active).'
            : 'Routine paused (Paused).',
      );
      _log(
        nextEnabled ? 'routine_resumed' : 'routine_paused',
        msg: nextEnabled ? 'routine resumed' : 'routine paused',
        botId: routine.botId ?? state.selectedBotId,
      );
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        clearBusy: true,
        errorMessage: _formatError(err),
      );
      _log(
        'routine_pause_failed',
        level: 'warn',
        msg: 'failed to toggle routine pause',
        botId: routine.botId ?? state.selectedBotId,
      );
    }
  }

  Future<void> runNow(Routine routine) async {
    if (state.isBusy || routine.id == null) return;
    state = state.copyWith(
      busyAction: 'run:${routine.id}',
      clearError: true,
      clearFeedback: true,
    );
    try {
      final gateway = ref.read(routinesGatewayProvider);
      final fired = await gateway.runRoutineNow(
        routine.id!,
        idempotencyKey: resolveIdempotencyKey(null),
      );
      if (!ref.mounted) return;
      final currentRuns = List<Routine>.from(
        state.runsByRoutineId[routine.id!] ?? const <Routine>[],
      );
      currentRuns.insert(0, fired);
      final nextRuns = Map<String, List<Routine>>.from(state.runsByRoutineId)
        ..[routine.id!] = List<Routine>.unmodifiable(currentRuns);

      state = state.copyWith(
        runsByRoutineId: nextRuns,
        selectedFireId: fired.fireId ?? state.selectedFireId,
        clearBusy: true,
        feedbackMessage: fired.queued == true
            ? 'Run queued for offline bot.'
            : 'Run started.',
      );
      _log(
        'routine_run_now',
        msg: 'routine triggered manually',
        botId: routine.botId ?? state.selectedBotId,
        runId: fired.runId ?? '',
      );
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        clearBusy: true,
        errorMessage: _formatError(err),
      );
      _log(
        'routine_run_now_failed',
        level: 'warn',
        msg: 'failed to trigger routine manually',
        botId: routine.botId ?? state.selectedBotId,
      );
    }
  }

  Future<void> rotateWebhook(Routine routine) async {
    if (state.isBusy || routine.id == null) return;
    state = state.copyWith(
      busyAction: 'webhook:${routine.id}',
      clearError: true,
      clearFeedback: true,
      clearOneTimeSecret: true,
    );
    try {
      final gateway = ref.read(routinesGatewayProvider);
      final rotated = await gateway.rotateRoutineWebhook(
        routine.id!,
        idempotencyKey: resolveIdempotencyKey(null),
      );
      if (!ref.mounted) return;
      final nextHooks =
          Map<String, RoutineWebhookView>.from(state.webhooksByRoutineId)
            ..[routine.id!] = rotated;
      final secret = rotated.oneTimeSecret?.trim();
      final hasSecret = secret != null && secret.isNotEmpty;

      state = state.copyWith(
        webhooksByRoutineId: nextHooks,
        oneTimeSecret: hasSecret ? secret : null,
        oneTimeSecretRoutineId: hasSecret ? routine.id : null,
        clearOneTimeSecret: !hasSecret,
        clearBusy: true,
        feedbackMessage: hasSecret
            ? 'Webhook secret rotated. Copy it now — it will not be shown again.'
            : 'Webhook rotated, but the server did not return a one-time secret.',
      );
      // Never log the rotated secret value.
      _log(
        'routine_webhook_rotated',
        msg: 'routine webhook secret rotated',
        botId: routine.botId ?? state.selectedBotId,
      );
    } catch (err) {
      if (!ref.mounted) return;
      final isNotImplemented =
          err is HugoApiException && err.statusCode == 501;
      final nextUnavailable = isNotImplemented
          ? (Set<String>.from(state.webhooksUnavailableRoutineIds)
            ..add(routine.id!))
          : state.webhooksUnavailableRoutineIds;
      state = state.copyWith(
        webhooksUnavailableRoutineIds: nextUnavailable,
        clearBusy: true,
        errorMessage: isNotImplemented
            ? 'Webhooks are not available yet on this server.'
            : _formatError(err),
      );
      _log(
        'routine_webhook_rotate_failed',
        level: 'warn',
        msg: 'failed to rotate routine webhook secret',
        botId: routine.botId ?? state.selectedBotId,
      );
    }
  }

  void dismissOneTimeSecret() {
    state = state.copyWith(clearOneTimeSecret: true);
  }

  void _log(
    String outcome, {
    required String msg,
    String level = 'info',
    String botId = '',
    String runId = '',
  }) {
    final buildInfo = ref.read(buildInfoProvider);
    final auth = ref.read(authStateProvider);
    ref.read(hugoShellLoggerProvider).emit(
          HugoShellLogRecord(
            ts: DateTime.now().toUtc(),
            level: level,
            msg: msg,
            event: kRoutinesLogEvent,
            service: HugoShellLogRecord.serviceName,
            version: buildInfo.version,
            commit: buildInfo.commit,
            traceId: _hexId(16),
            spanId: _hexId(8),
            accountId: auth.accountId,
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

  String _formatError(Object err) {
    if (err is HugoApiException) return err.message;
    return err.toString();
  }
}

final routinesControllerProvider =
    NotifierProvider.autoDispose<RoutinesController, RoutinesState>(
  RoutinesController.new,
);

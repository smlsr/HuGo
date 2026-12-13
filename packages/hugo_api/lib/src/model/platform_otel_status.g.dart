// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_otel_status.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformOtelStatusCWProxy {
  PlatformOtelStatus service(String? service);

  PlatformOtelStatus health(String? health);

  PlatformOtelStatus exporterMode(String? exporterMode);

  PlatformOtelStatus projectId(String? projectId);

  PlatformOtelStatus reloadMode(String? reloadMode);

  PlatformOtelStatus activeRevision(String? activeRevision);

  PlatformOtelStatus revisionNumber(int? revisionNumber);

  PlatformOtelStatus configDigest(String? configDigest);

  PlatformOtelStatus lastAction(String? lastAction);

  PlatformOtelStatus lastActionMode(String? lastActionMode);

  PlatformOtelStatus lastActionOutcome(String? lastActionOutcome);

  PlatformOtelStatus lastActionAt(DateTime? lastActionAt);

  PlatformOtelStatus healthCheckedAt(DateTime? healthCheckedAt);

  PlatformOtelStatus restartCount(int? restartCount);

  PlatformOtelStatus rolledBack(bool? rolledBack);

  PlatformOtelStatus rollbackRevision(String? rollbackRevision);

  PlatformOtelStatus auditId(String? auditId);

  PlatformOtelStatus error(String? error);

  PlatformOtelStatus revisions(List<PlatformOtelRevisionSummary>? revisions);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformOtelStatus(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformOtelStatus(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformOtelStatus call({
    String? service,
    String? health,
    String? exporterMode,
    String? projectId,
    String? reloadMode,
    String? activeRevision,
    int? revisionNumber,
    String? configDigest,
    String? lastAction,
    String? lastActionMode,
    String? lastActionOutcome,
    DateTime? lastActionAt,
    DateTime? healthCheckedAt,
    int? restartCount,
    bool? rolledBack,
    String? rollbackRevision,
    String? auditId,
    String? error,
    List<PlatformOtelRevisionSummary>? revisions,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformOtelStatus.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformOtelStatus.copyWith.fieldName(...)`
class _$PlatformOtelStatusCWProxyImpl implements _$PlatformOtelStatusCWProxy {
  const _$PlatformOtelStatusCWProxyImpl(this._value);

  final PlatformOtelStatus _value;

  @override
  PlatformOtelStatus service(String? service) => this(service: service);

  @override
  PlatformOtelStatus health(String? health) => this(health: health);

  @override
  PlatformOtelStatus exporterMode(String? exporterMode) =>
      this(exporterMode: exporterMode);

  @override
  PlatformOtelStatus projectId(String? projectId) => this(projectId: projectId);

  @override
  PlatformOtelStatus reloadMode(String? reloadMode) =>
      this(reloadMode: reloadMode);

  @override
  PlatformOtelStatus activeRevision(String? activeRevision) =>
      this(activeRevision: activeRevision);

  @override
  PlatformOtelStatus revisionNumber(int? revisionNumber) =>
      this(revisionNumber: revisionNumber);

  @override
  PlatformOtelStatus configDigest(String? configDigest) =>
      this(configDigest: configDigest);

  @override
  PlatformOtelStatus lastAction(String? lastAction) =>
      this(lastAction: lastAction);

  @override
  PlatformOtelStatus lastActionMode(String? lastActionMode) =>
      this(lastActionMode: lastActionMode);

  @override
  PlatformOtelStatus lastActionOutcome(String? lastActionOutcome) =>
      this(lastActionOutcome: lastActionOutcome);

  @override
  PlatformOtelStatus lastActionAt(DateTime? lastActionAt) =>
      this(lastActionAt: lastActionAt);

  @override
  PlatformOtelStatus healthCheckedAt(DateTime? healthCheckedAt) =>
      this(healthCheckedAt: healthCheckedAt);

  @override
  PlatformOtelStatus restartCount(int? restartCount) =>
      this(restartCount: restartCount);

  @override
  PlatformOtelStatus rolledBack(bool? rolledBack) =>
      this(rolledBack: rolledBack);

  @override
  PlatformOtelStatus rollbackRevision(String? rollbackRevision) =>
      this(rollbackRevision: rollbackRevision);

  @override
  PlatformOtelStatus auditId(String? auditId) => this(auditId: auditId);

  @override
  PlatformOtelStatus error(String? error) => this(error: error);

  @override
  PlatformOtelStatus revisions(List<PlatformOtelRevisionSummary>? revisions) =>
      this(revisions: revisions);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformOtelStatus(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformOtelStatus(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformOtelStatus call({
    Object? service = const $CopyWithPlaceholder(),
    Object? health = const $CopyWithPlaceholder(),
    Object? exporterMode = const $CopyWithPlaceholder(),
    Object? projectId = const $CopyWithPlaceholder(),
    Object? reloadMode = const $CopyWithPlaceholder(),
    Object? activeRevision = const $CopyWithPlaceholder(),
    Object? revisionNumber = const $CopyWithPlaceholder(),
    Object? configDigest = const $CopyWithPlaceholder(),
    Object? lastAction = const $CopyWithPlaceholder(),
    Object? lastActionMode = const $CopyWithPlaceholder(),
    Object? lastActionOutcome = const $CopyWithPlaceholder(),
    Object? lastActionAt = const $CopyWithPlaceholder(),
    Object? healthCheckedAt = const $CopyWithPlaceholder(),
    Object? restartCount = const $CopyWithPlaceholder(),
    Object? rolledBack = const $CopyWithPlaceholder(),
    Object? rollbackRevision = const $CopyWithPlaceholder(),
    Object? auditId = const $CopyWithPlaceholder(),
    Object? error = const $CopyWithPlaceholder(),
    Object? revisions = const $CopyWithPlaceholder(),
  }) {
    return PlatformOtelStatus(
      service: service == const $CopyWithPlaceholder()
          ? _value.service
          // ignore: cast_nullable_to_non_nullable
          : service as String?,
      health: health == const $CopyWithPlaceholder()
          ? _value.health
          // ignore: cast_nullable_to_non_nullable
          : health as String?,
      exporterMode: exporterMode == const $CopyWithPlaceholder()
          ? _value.exporterMode
          // ignore: cast_nullable_to_non_nullable
          : exporterMode as String?,
      projectId: projectId == const $CopyWithPlaceholder()
          ? _value.projectId
          // ignore: cast_nullable_to_non_nullable
          : projectId as String?,
      reloadMode: reloadMode == const $CopyWithPlaceholder()
          ? _value.reloadMode
          // ignore: cast_nullable_to_non_nullable
          : reloadMode as String?,
      activeRevision: activeRevision == const $CopyWithPlaceholder()
          ? _value.activeRevision
          // ignore: cast_nullable_to_non_nullable
          : activeRevision as String?,
      revisionNumber: revisionNumber == const $CopyWithPlaceholder()
          ? _value.revisionNumber
          // ignore: cast_nullable_to_non_nullable
          : revisionNumber as int?,
      configDigest: configDigest == const $CopyWithPlaceholder()
          ? _value.configDigest
          // ignore: cast_nullable_to_non_nullable
          : configDigest as String?,
      lastAction: lastAction == const $CopyWithPlaceholder()
          ? _value.lastAction
          // ignore: cast_nullable_to_non_nullable
          : lastAction as String?,
      lastActionMode: lastActionMode == const $CopyWithPlaceholder()
          ? _value.lastActionMode
          // ignore: cast_nullable_to_non_nullable
          : lastActionMode as String?,
      lastActionOutcome: lastActionOutcome == const $CopyWithPlaceholder()
          ? _value.lastActionOutcome
          // ignore: cast_nullable_to_non_nullable
          : lastActionOutcome as String?,
      lastActionAt: lastActionAt == const $CopyWithPlaceholder()
          ? _value.lastActionAt
          // ignore: cast_nullable_to_non_nullable
          : lastActionAt as DateTime?,
      healthCheckedAt: healthCheckedAt == const $CopyWithPlaceholder()
          ? _value.healthCheckedAt
          // ignore: cast_nullable_to_non_nullable
          : healthCheckedAt as DateTime?,
      restartCount: restartCount == const $CopyWithPlaceholder()
          ? _value.restartCount
          // ignore: cast_nullable_to_non_nullable
          : restartCount as int?,
      rolledBack: rolledBack == const $CopyWithPlaceholder()
          ? _value.rolledBack
          // ignore: cast_nullable_to_non_nullable
          : rolledBack as bool?,
      rollbackRevision: rollbackRevision == const $CopyWithPlaceholder()
          ? _value.rollbackRevision
          // ignore: cast_nullable_to_non_nullable
          : rollbackRevision as String?,
      auditId: auditId == const $CopyWithPlaceholder()
          ? _value.auditId
          // ignore: cast_nullable_to_non_nullable
          : auditId as String?,
      error: error == const $CopyWithPlaceholder()
          ? _value.error
          // ignore: cast_nullable_to_non_nullable
          : error as String?,
      revisions: revisions == const $CopyWithPlaceholder()
          ? _value.revisions
          // ignore: cast_nullable_to_non_nullable
          : revisions as List<PlatformOtelRevisionSummary>?,
    );
  }
}

extension $PlatformOtelStatusCopyWith on PlatformOtelStatus {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformOtelStatus.copyWith(...)` or like so:`instanceOfPlatformOtelStatus.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformOtelStatusCWProxy get copyWith =>
      _$PlatformOtelStatusCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformOtelStatus _$PlatformOtelStatusFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PlatformOtelStatus',
  json,
  ($checkedConvert) {
    final val = PlatformOtelStatus(
      service: $checkedConvert('service', (v) => v as String?),
      health: $checkedConvert('health', (v) => v as String?),
      exporterMode: $checkedConvert('exporter_mode', (v) => v as String?),
      projectId: $checkedConvert('project_id', (v) => v as String?),
      reloadMode: $checkedConvert('reload_mode', (v) => v as String?),
      activeRevision: $checkedConvert('active_revision', (v) => v as String?),
      revisionNumber: $checkedConvert(
        'revision_number',
        (v) => (v as num?)?.toInt(),
      ),
      configDigest: $checkedConvert('config_digest', (v) => v as String?),
      lastAction: $checkedConvert('last_action', (v) => v as String?),
      lastActionMode: $checkedConvert('last_action_mode', (v) => v as String?),
      lastActionOutcome: $checkedConvert(
        'last_action_outcome',
        (v) => v as String?,
      ),
      lastActionAt: $checkedConvert(
        'last_action_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      healthCheckedAt: $checkedConvert(
        'health_checked_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      restartCount: $checkedConvert(
        'restart_count',
        (v) => (v as num?)?.toInt(),
      ),
      rolledBack: $checkedConvert('rolled_back', (v) => v as bool?),
      rollbackRevision: $checkedConvert(
        'rollback_revision',
        (v) => v as String?,
      ),
      auditId: $checkedConvert('audit_id', (v) => v as String?),
      error: $checkedConvert('error', (v) => v as String?),
      revisions: $checkedConvert(
        'revisions',
        (v) => (v as List<dynamic>?)
            ?.map(
              (e) => PlatformOtelRevisionSummary.fromJson(
                e as Map<String, dynamic>,
              ),
            )
            .toList(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'exporterMode': 'exporter_mode',
    'projectId': 'project_id',
    'reloadMode': 'reload_mode',
    'activeRevision': 'active_revision',
    'revisionNumber': 'revision_number',
    'configDigest': 'config_digest',
    'lastAction': 'last_action',
    'lastActionMode': 'last_action_mode',
    'lastActionOutcome': 'last_action_outcome',
    'lastActionAt': 'last_action_at',
    'healthCheckedAt': 'health_checked_at',
    'restartCount': 'restart_count',
    'rolledBack': 'rolled_back',
    'rollbackRevision': 'rollback_revision',
    'auditId': 'audit_id',
  },
);

Map<String, dynamic> _$PlatformOtelStatusToJson(PlatformOtelStatus instance) =>
    <String, dynamic>{
      'service': ?instance.service,
      'health': ?instance.health,
      'exporter_mode': ?instance.exporterMode,
      'project_id': ?instance.projectId,
      'reload_mode': ?instance.reloadMode,
      'active_revision': ?instance.activeRevision,
      'revision_number': ?instance.revisionNumber,
      'config_digest': ?instance.configDigest,
      'last_action': ?instance.lastAction,
      'last_action_mode': ?instance.lastActionMode,
      'last_action_outcome': ?instance.lastActionOutcome,
      'last_action_at': ?instance.lastActionAt?.toIso8601String(),
      'health_checked_at': ?instance.healthCheckedAt?.toIso8601String(),
      'restart_count': ?instance.restartCount,
      'rolled_back': ?instance.rolledBack,
      'rollback_revision': ?instance.rollbackRevision,
      'audit_id': ?instance.auditId,
      'error': ?instance.error,
      'revisions': ?instance.revisions?.map((e) => e.toJson()).toList(),
    };

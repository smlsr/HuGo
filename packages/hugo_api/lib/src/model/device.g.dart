// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'device.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$DeviceCWProxy {
  Device id(String? id);

  Device name(String? name);

  Device kind(String? kind);

  Device version(String? version);

  Device lastSeenAt(DateTime? lastSeenAt);

  Device revokedAt(DateTime? revokedAt);

  Device createdAt(DateTime? createdAt);

  Device endpointKind(NotificationEndpointKind? endpointKind);

  Device tokenClass(TokenClass? tokenClass);

  Device expiresAt(DateTime? expiresAt);

  Device reauthRequired(bool? reauthRequired);

  Device createdByUserId(String? createdByUserId);

  Device createdByDisplayName(String? createdByDisplayName);

  Device createdByEmail(String? createdByEmail);

  Device runByUserId(String? runByUserId);

  Device runByDisplayName(String? runByDisplayName);

  Device runByEmail(String? runByEmail);

  Device currentPeriodCostCents(int? currentPeriodCostCents);

  Device activeTaskCount(int? activeTaskCount);

  Device latestPipelinePromptVersion(int? latestPipelinePromptVersion);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Device(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Device(...).copyWith(id: 12, name: "My name")
  /// ````
  Device call({
    String? id,
    String? name,
    String? kind,
    String? version,
    DateTime? lastSeenAt,
    DateTime? revokedAt,
    DateTime? createdAt,
    NotificationEndpointKind? endpointKind,
    TokenClass? tokenClass,
    DateTime? expiresAt,
    bool? reauthRequired,
    String? createdByUserId,
    String? createdByDisplayName,
    String? createdByEmail,
    String? runByUserId,
    String? runByDisplayName,
    String? runByEmail,
    int? currentPeriodCostCents,
    int? activeTaskCount,
    int? latestPipelinePromptVersion,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfDevice.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfDevice.copyWith.fieldName(...)`
class _$DeviceCWProxyImpl implements _$DeviceCWProxy {
  const _$DeviceCWProxyImpl(this._value);

  final Device _value;

  @override
  Device id(String? id) => this(id: id);

  @override
  Device name(String? name) => this(name: name);

  @override
  Device kind(String? kind) => this(kind: kind);

  @override
  Device version(String? version) => this(version: version);

  @override
  Device lastSeenAt(DateTime? lastSeenAt) => this(lastSeenAt: lastSeenAt);

  @override
  Device revokedAt(DateTime? revokedAt) => this(revokedAt: revokedAt);

  @override
  Device createdAt(DateTime? createdAt) => this(createdAt: createdAt);

  @override
  Device endpointKind(NotificationEndpointKind? endpointKind) =>
      this(endpointKind: endpointKind);

  @override
  Device tokenClass(TokenClass? tokenClass) => this(tokenClass: tokenClass);

  @override
  Device expiresAt(DateTime? expiresAt) => this(expiresAt: expiresAt);

  @override
  Device reauthRequired(bool? reauthRequired) =>
      this(reauthRequired: reauthRequired);

  @override
  Device createdByUserId(String? createdByUserId) =>
      this(createdByUserId: createdByUserId);

  @override
  Device createdByDisplayName(String? createdByDisplayName) =>
      this(createdByDisplayName: createdByDisplayName);

  @override
  Device createdByEmail(String? createdByEmail) =>
      this(createdByEmail: createdByEmail);

  @override
  Device runByUserId(String? runByUserId) => this(runByUserId: runByUserId);

  @override
  Device runByDisplayName(String? runByDisplayName) =>
      this(runByDisplayName: runByDisplayName);

  @override
  Device runByEmail(String? runByEmail) => this(runByEmail: runByEmail);

  @override
  Device currentPeriodCostCents(int? currentPeriodCostCents) =>
      this(currentPeriodCostCents: currentPeriodCostCents);

  @override
  Device activeTaskCount(int? activeTaskCount) =>
      this(activeTaskCount: activeTaskCount);

  @override
  Device latestPipelinePromptVersion(int? latestPipelinePromptVersion) =>
      this(latestPipelinePromptVersion: latestPipelinePromptVersion);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Device(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Device(...).copyWith(id: 12, name: "My name")
  /// ````
  Device call({
    Object? id = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? kind = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
    Object? lastSeenAt = const $CopyWithPlaceholder(),
    Object? revokedAt = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
    Object? endpointKind = const $CopyWithPlaceholder(),
    Object? tokenClass = const $CopyWithPlaceholder(),
    Object? expiresAt = const $CopyWithPlaceholder(),
    Object? reauthRequired = const $CopyWithPlaceholder(),
    Object? createdByUserId = const $CopyWithPlaceholder(),
    Object? createdByDisplayName = const $CopyWithPlaceholder(),
    Object? createdByEmail = const $CopyWithPlaceholder(),
    Object? runByUserId = const $CopyWithPlaceholder(),
    Object? runByDisplayName = const $CopyWithPlaceholder(),
    Object? runByEmail = const $CopyWithPlaceholder(),
    Object? currentPeriodCostCents = const $CopyWithPlaceholder(),
    Object? activeTaskCount = const $CopyWithPlaceholder(),
    Object? latestPipelinePromptVersion = const $CopyWithPlaceholder(),
  }) {
    return Device(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String?,
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String?,
      kind: kind == const $CopyWithPlaceholder()
          ? _value.kind
          // ignore: cast_nullable_to_non_nullable
          : kind as String?,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as String?,
      lastSeenAt: lastSeenAt == const $CopyWithPlaceholder()
          ? _value.lastSeenAt
          // ignore: cast_nullable_to_non_nullable
          : lastSeenAt as DateTime?,
      revokedAt: revokedAt == const $CopyWithPlaceholder()
          ? _value.revokedAt
          // ignore: cast_nullable_to_non_nullable
          : revokedAt as DateTime?,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime?,
      endpointKind: endpointKind == const $CopyWithPlaceholder()
          ? _value.endpointKind
          // ignore: cast_nullable_to_non_nullable
          : endpointKind as NotificationEndpointKind?,
      tokenClass: tokenClass == const $CopyWithPlaceholder()
          ? _value.tokenClass
          // ignore: cast_nullable_to_non_nullable
          : tokenClass as TokenClass?,
      expiresAt: expiresAt == const $CopyWithPlaceholder()
          ? _value.expiresAt
          // ignore: cast_nullable_to_non_nullable
          : expiresAt as DateTime?,
      reauthRequired: reauthRequired == const $CopyWithPlaceholder()
          ? _value.reauthRequired
          // ignore: cast_nullable_to_non_nullable
          : reauthRequired as bool?,
      createdByUserId: createdByUserId == const $CopyWithPlaceholder()
          ? _value.createdByUserId
          // ignore: cast_nullable_to_non_nullable
          : createdByUserId as String?,
      createdByDisplayName: createdByDisplayName == const $CopyWithPlaceholder()
          ? _value.createdByDisplayName
          // ignore: cast_nullable_to_non_nullable
          : createdByDisplayName as String?,
      createdByEmail: createdByEmail == const $CopyWithPlaceholder()
          ? _value.createdByEmail
          // ignore: cast_nullable_to_non_nullable
          : createdByEmail as String?,
      runByUserId: runByUserId == const $CopyWithPlaceholder()
          ? _value.runByUserId
          // ignore: cast_nullable_to_non_nullable
          : runByUserId as String?,
      runByDisplayName: runByDisplayName == const $CopyWithPlaceholder()
          ? _value.runByDisplayName
          // ignore: cast_nullable_to_non_nullable
          : runByDisplayName as String?,
      runByEmail: runByEmail == const $CopyWithPlaceholder()
          ? _value.runByEmail
          // ignore: cast_nullable_to_non_nullable
          : runByEmail as String?,
      currentPeriodCostCents:
          currentPeriodCostCents == const $CopyWithPlaceholder()
          ? _value.currentPeriodCostCents
          // ignore: cast_nullable_to_non_nullable
          : currentPeriodCostCents as int?,
      activeTaskCount: activeTaskCount == const $CopyWithPlaceholder()
          ? _value.activeTaskCount
          // ignore: cast_nullable_to_non_nullable
          : activeTaskCount as int?,
      latestPipelinePromptVersion:
          latestPipelinePromptVersion == const $CopyWithPlaceholder()
          ? _value.latestPipelinePromptVersion
          // ignore: cast_nullable_to_non_nullable
          : latestPipelinePromptVersion as int?,
    );
  }
}

extension $DeviceCopyWith on Device {
  /// Returns a callable class that can be used as follows: `instanceOfDevice.copyWith(...)` or like so:`instanceOfDevice.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$DeviceCWProxy get copyWith => _$DeviceCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

Device _$DeviceFromJson(Map<String, dynamic> json) => $checkedCreate(
  'Device',
  json,
  ($checkedConvert) {
    final val = Device(
      id: $checkedConvert('id', (v) => v as String?),
      name: $checkedConvert('name', (v) => v as String?),
      kind: $checkedConvert('kind', (v) => v as String?),
      version: $checkedConvert('version', (v) => v as String?),
      lastSeenAt: $checkedConvert(
        'last_seen_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      revokedAt: $checkedConvert(
        'revoked_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      createdAt: $checkedConvert(
        'created_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      endpointKind: $checkedConvert(
        'endpoint_kind',
        (v) => $enumDecodeNullable(_$NotificationEndpointKindEnumMap, v),
      ),
      tokenClass: $checkedConvert(
        'token_class',
        (v) => $enumDecodeNullable(_$TokenClassEnumMap, v),
      ),
      expiresAt: $checkedConvert(
        'expires_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      reauthRequired: $checkedConvert('reauth_required', (v) => v as bool?),
      createdByUserId: $checkedConvert(
        'created_by_user_id',
        (v) => v as String?,
      ),
      createdByDisplayName: $checkedConvert(
        'created_by_display_name',
        (v) => v as String?,
      ),
      createdByEmail: $checkedConvert('created_by_email', (v) => v as String?),
      runByUserId: $checkedConvert('run_by_user_id', (v) => v as String?),
      runByDisplayName: $checkedConvert(
        'run_by_display_name',
        (v) => v as String?,
      ),
      runByEmail: $checkedConvert('run_by_email', (v) => v as String?),
      currentPeriodCostCents: $checkedConvert(
        'current_period_cost_cents',
        (v) => (v as num?)?.toInt(),
      ),
      activeTaskCount: $checkedConvert(
        'active_task_count',
        (v) => (v as num?)?.toInt(),
      ),
      latestPipelinePromptVersion: $checkedConvert(
        'latest_pipeline_prompt_version',
        (v) => (v as num?)?.toInt(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'lastSeenAt': 'last_seen_at',
    'revokedAt': 'revoked_at',
    'createdAt': 'created_at',
    'endpointKind': 'endpoint_kind',
    'tokenClass': 'token_class',
    'expiresAt': 'expires_at',
    'reauthRequired': 'reauth_required',
    'createdByUserId': 'created_by_user_id',
    'createdByDisplayName': 'created_by_display_name',
    'createdByEmail': 'created_by_email',
    'runByUserId': 'run_by_user_id',
    'runByDisplayName': 'run_by_display_name',
    'runByEmail': 'run_by_email',
    'currentPeriodCostCents': 'current_period_cost_cents',
    'activeTaskCount': 'active_task_count',
    'latestPipelinePromptVersion': 'latest_pipeline_prompt_version',
  },
);

Map<String, dynamic> _$DeviceToJson(Device instance) => <String, dynamic>{
  'id': ?instance.id,
  'name': ?instance.name,
  'kind': ?instance.kind,
  'version': ?instance.version,
  'last_seen_at': ?instance.lastSeenAt?.toIso8601String(),
  'revoked_at': ?instance.revokedAt?.toIso8601String(),
  'created_at': ?instance.createdAt?.toIso8601String(),
  'endpoint_kind': ?_$NotificationEndpointKindEnumMap[instance.endpointKind],
  'token_class': ?_$TokenClassEnumMap[instance.tokenClass],
  'expires_at': ?instance.expiresAt?.toIso8601String(),
  'reauth_required': ?instance.reauthRequired,
  'created_by_user_id': ?instance.createdByUserId,
  'created_by_display_name': ?instance.createdByDisplayName,
  'created_by_email': ?instance.createdByEmail,
  'run_by_user_id': ?instance.runByUserId,
  'run_by_display_name': ?instance.runByDisplayName,
  'run_by_email': ?instance.runByEmail,
  'current_period_cost_cents': ?instance.currentPeriodCostCents,
  'active_task_count': ?instance.activeTaskCount,
  'latest_pipeline_prompt_version': ?instance.latestPipelinePromptVersion,
};

const _$NotificationEndpointKindEnumMap = {
  NotificationEndpointKind.NotificationEndpointKindIos: 'ios',
  NotificationEndpointKind.NotificationEndpointKindMacos: 'macos',
  NotificationEndpointKind.NotificationEndpointKindWindows: 'windows',
  NotificationEndpointKind.NotificationEndpointKindAndroid: 'android',
  NotificationEndpointKind.NotificationEndpointKindWeb: 'web',
  NotificationEndpointKind.NotificationEndpointKindCompanion: 'companion',
};

const _$TokenClassEnumMap = {
  TokenClass.TokenClassWebSession: 'web_session',
  TokenClass.TokenClassInteractiveApp: 'interactive_app',
  TokenClass.TokenClassCompanionDaemon: 'companion_daemon',
  TokenClass.TokenClassSubagentWorker: 'subagent_worker',
  TokenClass.TokenClassApiKey: 'api_key',
};

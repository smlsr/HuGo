// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_config_validation_result.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformConfigValidationResultCWProxy {
  PlatformConfigValidationResult ok(bool? ok);

  PlatformConfigValidationResult messages(List<String>? messages);

  PlatformConfigValidationResult revision(String? revision);

  PlatformConfigValidationResult providerId(String? providerId);

  PlatformConfigValidationResult googleBackendMode(String? googleBackendMode);

  PlatformConfigValidationResult health(String? health);

  PlatformConfigValidationResult latencyMs(int? latencyMs);

  PlatformConfigValidationResult checkedAt(DateTime? checkedAt);

  PlatformConfigValidationResult auditId(String? auditId);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformConfigValidationResult(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformConfigValidationResult(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformConfigValidationResult call({
    bool? ok,
    List<String>? messages,
    String? revision,
    String? providerId,
    String? googleBackendMode,
    String? health,
    int? latencyMs,
    DateTime? checkedAt,
    String? auditId,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformConfigValidationResult.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformConfigValidationResult.copyWith.fieldName(...)`
class _$PlatformConfigValidationResultCWProxyImpl
    implements _$PlatformConfigValidationResultCWProxy {
  const _$PlatformConfigValidationResultCWProxyImpl(this._value);

  final PlatformConfigValidationResult _value;

  @override
  PlatformConfigValidationResult ok(bool? ok) => this(ok: ok);

  @override
  PlatformConfigValidationResult messages(List<String>? messages) =>
      this(messages: messages);

  @override
  PlatformConfigValidationResult revision(String? revision) =>
      this(revision: revision);

  @override
  PlatformConfigValidationResult providerId(String? providerId) =>
      this(providerId: providerId);

  @override
  PlatformConfigValidationResult googleBackendMode(String? googleBackendMode) =>
      this(googleBackendMode: googleBackendMode);

  @override
  PlatformConfigValidationResult health(String? health) => this(health: health);

  @override
  PlatformConfigValidationResult latencyMs(int? latencyMs) =>
      this(latencyMs: latencyMs);

  @override
  PlatformConfigValidationResult checkedAt(DateTime? checkedAt) =>
      this(checkedAt: checkedAt);

  @override
  PlatformConfigValidationResult auditId(String? auditId) =>
      this(auditId: auditId);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformConfigValidationResult(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformConfigValidationResult(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformConfigValidationResult call({
    Object? ok = const $CopyWithPlaceholder(),
    Object? messages = const $CopyWithPlaceholder(),
    Object? revision = const $CopyWithPlaceholder(),
    Object? providerId = const $CopyWithPlaceholder(),
    Object? googleBackendMode = const $CopyWithPlaceholder(),
    Object? health = const $CopyWithPlaceholder(),
    Object? latencyMs = const $CopyWithPlaceholder(),
    Object? checkedAt = const $CopyWithPlaceholder(),
    Object? auditId = const $CopyWithPlaceholder(),
  }) {
    return PlatformConfigValidationResult(
      ok: ok == const $CopyWithPlaceholder()
          ? _value.ok
          // ignore: cast_nullable_to_non_nullable
          : ok as bool?,
      messages: messages == const $CopyWithPlaceholder()
          ? _value.messages
          // ignore: cast_nullable_to_non_nullable
          : messages as List<String>?,
      revision: revision == const $CopyWithPlaceholder()
          ? _value.revision
          // ignore: cast_nullable_to_non_nullable
          : revision as String?,
      providerId: providerId == const $CopyWithPlaceholder()
          ? _value.providerId
          // ignore: cast_nullable_to_non_nullable
          : providerId as String?,
      googleBackendMode: googleBackendMode == const $CopyWithPlaceholder()
          ? _value.googleBackendMode
          // ignore: cast_nullable_to_non_nullable
          : googleBackendMode as String?,
      health: health == const $CopyWithPlaceholder()
          ? _value.health
          // ignore: cast_nullable_to_non_nullable
          : health as String?,
      latencyMs: latencyMs == const $CopyWithPlaceholder()
          ? _value.latencyMs
          // ignore: cast_nullable_to_non_nullable
          : latencyMs as int?,
      checkedAt: checkedAt == const $CopyWithPlaceholder()
          ? _value.checkedAt
          // ignore: cast_nullable_to_non_nullable
          : checkedAt as DateTime?,
      auditId: auditId == const $CopyWithPlaceholder()
          ? _value.auditId
          // ignore: cast_nullable_to_non_nullable
          : auditId as String?,
    );
  }
}

extension $PlatformConfigValidationResultCopyWith
    on PlatformConfigValidationResult {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformConfigValidationResult.copyWith(...)` or like so:`instanceOfPlatformConfigValidationResult.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformConfigValidationResultCWProxy get copyWith =>
      _$PlatformConfigValidationResultCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformConfigValidationResult _$PlatformConfigValidationResultFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PlatformConfigValidationResult',
  json,
  ($checkedConvert) {
    final val = PlatformConfigValidationResult(
      ok: $checkedConvert('ok', (v) => v as bool?),
      messages: $checkedConvert(
        'messages',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      revision: $checkedConvert('revision', (v) => v as String?),
      providerId: $checkedConvert('provider_id', (v) => v as String?),
      googleBackendMode: $checkedConvert(
        'google_backend_mode',
        (v) => v as String?,
      ),
      health: $checkedConvert('health', (v) => v as String?),
      latencyMs: $checkedConvert('latency_ms', (v) => (v as num?)?.toInt()),
      checkedAt: $checkedConvert(
        'checked_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      auditId: $checkedConvert('audit_id', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'providerId': 'provider_id',
    'googleBackendMode': 'google_backend_mode',
    'latencyMs': 'latency_ms',
    'checkedAt': 'checked_at',
    'auditId': 'audit_id',
  },
);

Map<String, dynamic> _$PlatformConfigValidationResultToJson(
  PlatformConfigValidationResult instance,
) => <String, dynamic>{
  'ok': ?instance.ok,
  'messages': ?instance.messages,
  'revision': ?instance.revision,
  'provider_id': ?instance.providerId,
  'google_backend_mode': ?instance.googleBackendMode,
  'health': ?instance.health,
  'latency_ms': ?instance.latencyMs,
  'checked_at': ?instance.checkedAt?.toIso8601String(),
  'audit_id': ?instance.auditId,
};

// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'skill_rollback_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$SkillRollbackRequestCWProxy {
  SkillRollbackRequest targetRevision(int? targetRevision);

  SkillRollbackRequest baseRevision(int? baseRevision);

  SkillRollbackRequest deviceId(String? deviceId);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SkillRollbackRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SkillRollbackRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  SkillRollbackRequest call({
    int? targetRevision,
    int? baseRevision,
    String? deviceId,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfSkillRollbackRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfSkillRollbackRequest.copyWith.fieldName(...)`
class _$SkillRollbackRequestCWProxyImpl
    implements _$SkillRollbackRequestCWProxy {
  const _$SkillRollbackRequestCWProxyImpl(this._value);

  final SkillRollbackRequest _value;

  @override
  SkillRollbackRequest targetRevision(int? targetRevision) =>
      this(targetRevision: targetRevision);

  @override
  SkillRollbackRequest baseRevision(int? baseRevision) =>
      this(baseRevision: baseRevision);

  @override
  SkillRollbackRequest deviceId(String? deviceId) => this(deviceId: deviceId);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SkillRollbackRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SkillRollbackRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  SkillRollbackRequest call({
    Object? targetRevision = const $CopyWithPlaceholder(),
    Object? baseRevision = const $CopyWithPlaceholder(),
    Object? deviceId = const $CopyWithPlaceholder(),
  }) {
    return SkillRollbackRequest(
      targetRevision: targetRevision == const $CopyWithPlaceholder()
          ? _value.targetRevision
          // ignore: cast_nullable_to_non_nullable
          : targetRevision as int?,
      baseRevision: baseRevision == const $CopyWithPlaceholder()
          ? _value.baseRevision
          // ignore: cast_nullable_to_non_nullable
          : baseRevision as int?,
      deviceId: deviceId == const $CopyWithPlaceholder()
          ? _value.deviceId
          // ignore: cast_nullable_to_non_nullable
          : deviceId as String?,
    );
  }
}

extension $SkillRollbackRequestCopyWith on SkillRollbackRequest {
  /// Returns a callable class that can be used as follows: `instanceOfSkillRollbackRequest.copyWith(...)` or like so:`instanceOfSkillRollbackRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$SkillRollbackRequestCWProxy get copyWith =>
      _$SkillRollbackRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

SkillRollbackRequest _$SkillRollbackRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'SkillRollbackRequest',
  json,
  ($checkedConvert) {
    final val = SkillRollbackRequest(
      targetRevision: $checkedConvert(
        'target_revision',
        (v) => (v as num?)?.toInt(),
      ),
      baseRevision: $checkedConvert(
        'base_revision',
        (v) => (v as num?)?.toInt(),
      ),
      deviceId: $checkedConvert('device_id', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'targetRevision': 'target_revision',
    'baseRevision': 'base_revision',
    'deviceId': 'device_id',
  },
);

Map<String, dynamic> _$SkillRollbackRequestToJson(
  SkillRollbackRequest instance,
) => <String, dynamic>{
  'target_revision': ?instance.targetRevision,
  'base_revision': ?instance.baseRevision,
  'device_id': ?instance.deviceId,
};

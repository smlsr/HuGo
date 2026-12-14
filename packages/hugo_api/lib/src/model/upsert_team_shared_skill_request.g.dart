// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'upsert_team_shared_skill_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$UpsertTeamSharedSkillRequestCWProxy {
  UpsertTeamSharedSkillRequest skillKey(String skillKey);

  UpsertTeamSharedSkillRequest displayName(String displayName);

  UpsertTeamSharedSkillRequest description(String? description);

  UpsertTeamSharedSkillRequest enabled(bool? enabled);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UpsertTeamSharedSkillRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UpsertTeamSharedSkillRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  UpsertTeamSharedSkillRequest call({
    String skillKey,
    String displayName,
    String? description,
    bool? enabled,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfUpsertTeamSharedSkillRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfUpsertTeamSharedSkillRequest.copyWith.fieldName(...)`
class _$UpsertTeamSharedSkillRequestCWProxyImpl
    implements _$UpsertTeamSharedSkillRequestCWProxy {
  const _$UpsertTeamSharedSkillRequestCWProxyImpl(this._value);

  final UpsertTeamSharedSkillRequest _value;

  @override
  UpsertTeamSharedSkillRequest skillKey(String skillKey) =>
      this(skillKey: skillKey);

  @override
  UpsertTeamSharedSkillRequest displayName(String displayName) =>
      this(displayName: displayName);

  @override
  UpsertTeamSharedSkillRequest description(String? description) =>
      this(description: description);

  @override
  UpsertTeamSharedSkillRequest enabled(bool? enabled) => this(enabled: enabled);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `UpsertTeamSharedSkillRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// UpsertTeamSharedSkillRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  UpsertTeamSharedSkillRequest call({
    Object? skillKey = const $CopyWithPlaceholder(),
    Object? displayName = const $CopyWithPlaceholder(),
    Object? description = const $CopyWithPlaceholder(),
    Object? enabled = const $CopyWithPlaceholder(),
  }) {
    return UpsertTeamSharedSkillRequest(
      skillKey: skillKey == const $CopyWithPlaceholder()
          ? _value.skillKey
          // ignore: cast_nullable_to_non_nullable
          : skillKey as String,
      displayName: displayName == const $CopyWithPlaceholder()
          ? _value.displayName
          // ignore: cast_nullable_to_non_nullable
          : displayName as String,
      description: description == const $CopyWithPlaceholder()
          ? _value.description
          // ignore: cast_nullable_to_non_nullable
          : description as String?,
      enabled: enabled == const $CopyWithPlaceholder()
          ? _value.enabled
          // ignore: cast_nullable_to_non_nullable
          : enabled as bool?,
    );
  }
}

extension $UpsertTeamSharedSkillRequestCopyWith
    on UpsertTeamSharedSkillRequest {
  /// Returns a callable class that can be used as follows: `instanceOfUpsertTeamSharedSkillRequest.copyWith(...)` or like so:`instanceOfUpsertTeamSharedSkillRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$UpsertTeamSharedSkillRequestCWProxy get copyWith =>
      _$UpsertTeamSharedSkillRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

UpsertTeamSharedSkillRequest _$UpsertTeamSharedSkillRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'UpsertTeamSharedSkillRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['skill_key', 'display_name']);
    final val = UpsertTeamSharedSkillRequest(
      skillKey: $checkedConvert('skill_key', (v) => v as String),
      displayName: $checkedConvert('display_name', (v) => v as String),
      description: $checkedConvert('description', (v) => v as String?),
      enabled: $checkedConvert('enabled', (v) => v as bool?),
    );
    return val;
  },
  fieldKeyMap: const {'skillKey': 'skill_key', 'displayName': 'display_name'},
);

Map<String, dynamic> _$UpsertTeamSharedSkillRequestToJson(
  UpsertTeamSharedSkillRequest instance,
) => <String, dynamic>{
  'skill_key': instance.skillKey,
  'display_name': instance.displayName,
  'description': ?instance.description,
  'enabled': ?instance.enabled,
};

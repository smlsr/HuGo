// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'team_shared_skill.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$TeamSharedSkillCWProxy {
  TeamSharedSkill id(String id);

  TeamSharedSkill accountId(String accountId);

  TeamSharedSkill skillKey(String skillKey);

  TeamSharedSkill displayName(String displayName);

  TeamSharedSkill description(String description);

  TeamSharedSkill enabled(bool enabled);

  TeamSharedSkill updatedBy(String updatedBy);

  TeamSharedSkill createdAt(DateTime createdAt);

  TeamSharedSkill updatedAt(DateTime updatedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TeamSharedSkill(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TeamSharedSkill(...).copyWith(id: 12, name: "My name")
  /// ````
  TeamSharedSkill call({
    String id,
    String accountId,
    String skillKey,
    String displayName,
    String description,
    bool enabled,
    String updatedBy,
    DateTime createdAt,
    DateTime updatedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfTeamSharedSkill.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfTeamSharedSkill.copyWith.fieldName(...)`
class _$TeamSharedSkillCWProxyImpl implements _$TeamSharedSkillCWProxy {
  const _$TeamSharedSkillCWProxyImpl(this._value);

  final TeamSharedSkill _value;

  @override
  TeamSharedSkill id(String id) => this(id: id);

  @override
  TeamSharedSkill accountId(String accountId) => this(accountId: accountId);

  @override
  TeamSharedSkill skillKey(String skillKey) => this(skillKey: skillKey);

  @override
  TeamSharedSkill displayName(String displayName) =>
      this(displayName: displayName);

  @override
  TeamSharedSkill description(String description) =>
      this(description: description);

  @override
  TeamSharedSkill enabled(bool enabled) => this(enabled: enabled);

  @override
  TeamSharedSkill updatedBy(String updatedBy) => this(updatedBy: updatedBy);

  @override
  TeamSharedSkill createdAt(DateTime createdAt) => this(createdAt: createdAt);

  @override
  TeamSharedSkill updatedAt(DateTime updatedAt) => this(updatedAt: updatedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TeamSharedSkill(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TeamSharedSkill(...).copyWith(id: 12, name: "My name")
  /// ````
  TeamSharedSkill call({
    Object? id = const $CopyWithPlaceholder(),
    Object? accountId = const $CopyWithPlaceholder(),
    Object? skillKey = const $CopyWithPlaceholder(),
    Object? displayName = const $CopyWithPlaceholder(),
    Object? description = const $CopyWithPlaceholder(),
    Object? enabled = const $CopyWithPlaceholder(),
    Object? updatedBy = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
    Object? updatedAt = const $CopyWithPlaceholder(),
  }) {
    return TeamSharedSkill(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      accountId: accountId == const $CopyWithPlaceholder()
          ? _value.accountId
          // ignore: cast_nullable_to_non_nullable
          : accountId as String,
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
          : description as String,
      enabled: enabled == const $CopyWithPlaceholder()
          ? _value.enabled
          // ignore: cast_nullable_to_non_nullable
          : enabled as bool,
      updatedBy: updatedBy == const $CopyWithPlaceholder()
          ? _value.updatedBy
          // ignore: cast_nullable_to_non_nullable
          : updatedBy as String,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime,
      updatedAt: updatedAt == const $CopyWithPlaceholder()
          ? _value.updatedAt
          // ignore: cast_nullable_to_non_nullable
          : updatedAt as DateTime,
    );
  }
}

extension $TeamSharedSkillCopyWith on TeamSharedSkill {
  /// Returns a callable class that can be used as follows: `instanceOfTeamSharedSkill.copyWith(...)` or like so:`instanceOfTeamSharedSkill.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$TeamSharedSkillCWProxy get copyWith => _$TeamSharedSkillCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

TeamSharedSkill _$TeamSharedSkillFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'TeamSharedSkill',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'id',
            'account_id',
            'skill_key',
            'display_name',
            'description',
            'enabled',
            'updated_by',
            'created_at',
            'updated_at',
          ],
        );
        final val = TeamSharedSkill(
          id: $checkedConvert('id', (v) => v as String),
          accountId: $checkedConvert('account_id', (v) => v as String),
          skillKey: $checkedConvert('skill_key', (v) => v as String),
          displayName: $checkedConvert('display_name', (v) => v as String),
          description: $checkedConvert('description', (v) => v as String),
          enabled: $checkedConvert('enabled', (v) => v as bool),
          updatedBy: $checkedConvert('updated_by', (v) => v as String),
          createdAt: $checkedConvert(
            'created_at',
            (v) => DateTime.parse(v as String),
          ),
          updatedAt: $checkedConvert(
            'updated_at',
            (v) => DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'accountId': 'account_id',
        'skillKey': 'skill_key',
        'displayName': 'display_name',
        'updatedBy': 'updated_by',
        'createdAt': 'created_at',
        'updatedAt': 'updated_at',
      },
    );

Map<String, dynamic> _$TeamSharedSkillToJson(TeamSharedSkill instance) =>
    <String, dynamic>{
      'id': instance.id,
      'account_id': instance.accountId,
      'skill_key': instance.skillKey,
      'display_name': instance.displayName,
      'description': instance.description,
      'enabled': instance.enabled,
      'updated_by': instance.updatedBy,
      'created_at': instance.createdAt.toIso8601String(),
      'updated_at': instance.updatedAt.toIso8601String(),
    };

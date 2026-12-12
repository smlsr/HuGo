// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'member_allocation.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$MemberAllocationCWProxy {
  MemberAllocation userId(String userId);

  MemberAllocation maxCompanions(int? maxCompanions);

  MemberAllocation maxBots(int? maxBots);

  MemberAllocation maxAlwaysOn(int? maxAlwaysOn);

  MemberAllocation computerHoursPerMo(int? computerHoursPerMo);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `MemberAllocation(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// MemberAllocation(...).copyWith(id: 12, name: "My name")
  /// ````
  MemberAllocation call({
    String userId,
    int? maxCompanions,
    int? maxBots,
    int? maxAlwaysOn,
    int? computerHoursPerMo,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfMemberAllocation.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfMemberAllocation.copyWith.fieldName(...)`
class _$MemberAllocationCWProxyImpl implements _$MemberAllocationCWProxy {
  const _$MemberAllocationCWProxyImpl(this._value);

  final MemberAllocation _value;

  @override
  MemberAllocation userId(String userId) => this(userId: userId);

  @override
  MemberAllocation maxCompanions(int? maxCompanions) =>
      this(maxCompanions: maxCompanions);

  @override
  MemberAllocation maxBots(int? maxBots) => this(maxBots: maxBots);

  @override
  MemberAllocation maxAlwaysOn(int? maxAlwaysOn) =>
      this(maxAlwaysOn: maxAlwaysOn);

  @override
  MemberAllocation computerHoursPerMo(int? computerHoursPerMo) =>
      this(computerHoursPerMo: computerHoursPerMo);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `MemberAllocation(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// MemberAllocation(...).copyWith(id: 12, name: "My name")
  /// ````
  MemberAllocation call({
    Object? userId = const $CopyWithPlaceholder(),
    Object? maxCompanions = const $CopyWithPlaceholder(),
    Object? maxBots = const $CopyWithPlaceholder(),
    Object? maxAlwaysOn = const $CopyWithPlaceholder(),
    Object? computerHoursPerMo = const $CopyWithPlaceholder(),
  }) {
    return MemberAllocation(
      userId: userId == const $CopyWithPlaceholder()
          ? _value.userId
          // ignore: cast_nullable_to_non_nullable
          : userId as String,
      maxCompanions: maxCompanions == const $CopyWithPlaceholder()
          ? _value.maxCompanions
          // ignore: cast_nullable_to_non_nullable
          : maxCompanions as int?,
      maxBots: maxBots == const $CopyWithPlaceholder()
          ? _value.maxBots
          // ignore: cast_nullable_to_non_nullable
          : maxBots as int?,
      maxAlwaysOn: maxAlwaysOn == const $CopyWithPlaceholder()
          ? _value.maxAlwaysOn
          // ignore: cast_nullable_to_non_nullable
          : maxAlwaysOn as int?,
      computerHoursPerMo: computerHoursPerMo == const $CopyWithPlaceholder()
          ? _value.computerHoursPerMo
          // ignore: cast_nullable_to_non_nullable
          : computerHoursPerMo as int?,
    );
  }
}

extension $MemberAllocationCopyWith on MemberAllocation {
  /// Returns a callable class that can be used as follows: `instanceOfMemberAllocation.copyWith(...)` or like so:`instanceOfMemberAllocation.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$MemberAllocationCWProxy get copyWith => _$MemberAllocationCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

MemberAllocation _$MemberAllocationFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'MemberAllocation',
      json,
      ($checkedConvert) {
        $checkKeys(json, requiredKeys: const ['user_id']);
        final val = MemberAllocation(
          userId: $checkedConvert('user_id', (v) => v as String),
          maxCompanions: $checkedConvert(
            'max_companions',
            (v) => (v as num?)?.toInt(),
          ),
          maxBots: $checkedConvert('max_bots', (v) => (v as num?)?.toInt()),
          maxAlwaysOn: $checkedConvert(
            'max_always_on',
            (v) => (v as num?)?.toInt(),
          ),
          computerHoursPerMo: $checkedConvert(
            'computer_hours_per_mo',
            (v) => (v as num?)?.toInt(),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'userId': 'user_id',
        'maxCompanions': 'max_companions',
        'maxBots': 'max_bots',
        'maxAlwaysOn': 'max_always_on',
        'computerHoursPerMo': 'computer_hours_per_mo',
      },
    );

Map<String, dynamic> _$MemberAllocationToJson(MemberAllocation instance) =>
    <String, dynamic>{
      'user_id': instance.userId,
      'max_companions': ?instance.maxCompanions,
      'max_bots': ?instance.maxBots,
      'max_always_on': ?instance.maxAlwaysOn,
      'computer_hours_per_mo': ?instance.computerHoursPerMo,
    };

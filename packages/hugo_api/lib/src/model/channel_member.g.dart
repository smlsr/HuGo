// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'channel_member.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ChannelMemberCWProxy {
  ChannelMember memberKind(ChannelMemberMemberKindEnum memberKind);

  ChannelMember memberId(String memberId);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ChannelMember(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ChannelMember(...).copyWith(id: 12, name: "My name")
  /// ````
  ChannelMember call({ChannelMemberMemberKindEnum memberKind, String memberId});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfChannelMember.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfChannelMember.copyWith.fieldName(...)`
class _$ChannelMemberCWProxyImpl implements _$ChannelMemberCWProxy {
  const _$ChannelMemberCWProxyImpl(this._value);

  final ChannelMember _value;

  @override
  ChannelMember memberKind(ChannelMemberMemberKindEnum memberKind) =>
      this(memberKind: memberKind);

  @override
  ChannelMember memberId(String memberId) => this(memberId: memberId);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ChannelMember(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ChannelMember(...).copyWith(id: 12, name: "My name")
  /// ````
  ChannelMember call({
    Object? memberKind = const $CopyWithPlaceholder(),
    Object? memberId = const $CopyWithPlaceholder(),
  }) {
    return ChannelMember(
      memberKind: memberKind == const $CopyWithPlaceholder()
          ? _value.memberKind
          // ignore: cast_nullable_to_non_nullable
          : memberKind as ChannelMemberMemberKindEnum,
      memberId: memberId == const $CopyWithPlaceholder()
          ? _value.memberId
          // ignore: cast_nullable_to_non_nullable
          : memberId as String,
    );
  }
}

extension $ChannelMemberCopyWith on ChannelMember {
  /// Returns a callable class that can be used as follows: `instanceOfChannelMember.copyWith(...)` or like so:`instanceOfChannelMember.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ChannelMemberCWProxy get copyWith => _$ChannelMemberCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ChannelMember _$ChannelMemberFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'ChannelMember',
      json,
      ($checkedConvert) {
        $checkKeys(json, requiredKeys: const ['member_kind', 'member_id']);
        final val = ChannelMember(
          memberKind: $checkedConvert(
            'member_kind',
            (v) => $enumDecode(_$ChannelMemberMemberKindEnumEnumMap, v),
          ),
          memberId: $checkedConvert('member_id', (v) => v as String),
        );
        return val;
      },
      fieldKeyMap: const {'memberKind': 'member_kind', 'memberId': 'member_id'},
    );

Map<String, dynamic> _$ChannelMemberToJson(ChannelMember instance) =>
    <String, dynamic>{
      'member_kind': _$ChannelMemberMemberKindEnumEnumMap[instance.memberKind]!,
      'member_id': instance.memberId,
    };

const _$ChannelMemberMemberKindEnumEnumMap = {
  ChannelMemberMemberKindEnum.bot: 'bot',
  ChannelMemberMemberKindEnum.user: 'user',
};

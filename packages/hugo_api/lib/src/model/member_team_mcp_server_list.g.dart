// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'member_team_mcp_server_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$MemberTeamMcpServerListCWProxy {
  MemberTeamMcpServerList items(List<MemberTeamMcpServer> items);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `MemberTeamMcpServerList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// MemberTeamMcpServerList(...).copyWith(id: 12, name: "My name")
  /// ````
  MemberTeamMcpServerList call({List<MemberTeamMcpServer> items});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfMemberTeamMcpServerList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfMemberTeamMcpServerList.copyWith.fieldName(...)`
class _$MemberTeamMcpServerListCWProxyImpl
    implements _$MemberTeamMcpServerListCWProxy {
  const _$MemberTeamMcpServerListCWProxyImpl(this._value);

  final MemberTeamMcpServerList _value;

  @override
  MemberTeamMcpServerList items(List<MemberTeamMcpServer> items) =>
      this(items: items);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `MemberTeamMcpServerList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// MemberTeamMcpServerList(...).copyWith(id: 12, name: "My name")
  /// ````
  MemberTeamMcpServerList call({Object? items = const $CopyWithPlaceholder()}) {
    return MemberTeamMcpServerList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<MemberTeamMcpServer>,
    );
  }
}

extension $MemberTeamMcpServerListCopyWith on MemberTeamMcpServerList {
  /// Returns a callable class that can be used as follows: `instanceOfMemberTeamMcpServerList.copyWith(...)` or like so:`instanceOfMemberTeamMcpServerList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$MemberTeamMcpServerListCWProxy get copyWith =>
      _$MemberTeamMcpServerListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

MemberTeamMcpServerList _$MemberTeamMcpServerListFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('MemberTeamMcpServerList', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['items']);
  final val = MemberTeamMcpServerList(
    items: $checkedConvert(
      'items',
      (v) => (v as List<dynamic>)
          .map((e) => MemberTeamMcpServer.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
  );
  return val;
});

Map<String, dynamic> _$MemberTeamMcpServerListToJson(
  MemberTeamMcpServerList instance,
) => <String, dynamic>{'items': instance.items.map((e) => e.toJson()).toList()};

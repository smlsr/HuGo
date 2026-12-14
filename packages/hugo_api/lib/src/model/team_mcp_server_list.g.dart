// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'team_mcp_server_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$TeamMcpServerListCWProxy {
  TeamMcpServerList items(List<TeamMcpServer> items);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TeamMcpServerList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TeamMcpServerList(...).copyWith(id: 12, name: "My name")
  /// ````
  TeamMcpServerList call({List<TeamMcpServer> items});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfTeamMcpServerList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfTeamMcpServerList.copyWith.fieldName(...)`
class _$TeamMcpServerListCWProxyImpl implements _$TeamMcpServerListCWProxy {
  const _$TeamMcpServerListCWProxyImpl(this._value);

  final TeamMcpServerList _value;

  @override
  TeamMcpServerList items(List<TeamMcpServer> items) => this(items: items);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TeamMcpServerList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TeamMcpServerList(...).copyWith(id: 12, name: "My name")
  /// ````
  TeamMcpServerList call({Object? items = const $CopyWithPlaceholder()}) {
    return TeamMcpServerList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<TeamMcpServer>,
    );
  }
}

extension $TeamMcpServerListCopyWith on TeamMcpServerList {
  /// Returns a callable class that can be used as follows: `instanceOfTeamMcpServerList.copyWith(...)` or like so:`instanceOfTeamMcpServerList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$TeamMcpServerListCWProxy get copyWith =>
      _$TeamMcpServerListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

TeamMcpServerList _$TeamMcpServerListFromJson(Map<String, dynamic> json) =>
    $checkedCreate('TeamMcpServerList', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['items']);
      final val = TeamMcpServerList(
        items: $checkedConvert(
          'items',
          (v) => (v as List<dynamic>)
              .map((e) => TeamMcpServer.fromJson(e as Map<String, dynamic>))
              .toList(),
        ),
      );
      return val;
    });

Map<String, dynamic> _$TeamMcpServerListToJson(TeamMcpServerList instance) =>
    <String, dynamic>{'items': instance.items.map((e) => e.toJson()).toList()};

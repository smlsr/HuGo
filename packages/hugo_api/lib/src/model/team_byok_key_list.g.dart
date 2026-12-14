// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'team_byok_key_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$TeamByokKeyListCWProxy {
  TeamByokKeyList items(List<TeamByokKey> items);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TeamByokKeyList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TeamByokKeyList(...).copyWith(id: 12, name: "My name")
  /// ````
  TeamByokKeyList call({List<TeamByokKey> items});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfTeamByokKeyList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfTeamByokKeyList.copyWith.fieldName(...)`
class _$TeamByokKeyListCWProxyImpl implements _$TeamByokKeyListCWProxy {
  const _$TeamByokKeyListCWProxyImpl(this._value);

  final TeamByokKeyList _value;

  @override
  TeamByokKeyList items(List<TeamByokKey> items) => this(items: items);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TeamByokKeyList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TeamByokKeyList(...).copyWith(id: 12, name: "My name")
  /// ````
  TeamByokKeyList call({Object? items = const $CopyWithPlaceholder()}) {
    return TeamByokKeyList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<TeamByokKey>,
    );
  }
}

extension $TeamByokKeyListCopyWith on TeamByokKeyList {
  /// Returns a callable class that can be used as follows: `instanceOfTeamByokKeyList.copyWith(...)` or like so:`instanceOfTeamByokKeyList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$TeamByokKeyListCWProxy get copyWith => _$TeamByokKeyListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

TeamByokKeyList _$TeamByokKeyListFromJson(Map<String, dynamic> json) =>
    $checkedCreate('TeamByokKeyList', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['items']);
      final val = TeamByokKeyList(
        items: $checkedConvert(
          'items',
          (v) => (v as List<dynamic>)
              .map((e) => TeamByokKey.fromJson(e as Map<String, dynamic>))
              .toList(),
        ),
      );
      return val;
    });

Map<String, dynamic> _$TeamByokKeyListToJson(TeamByokKeyList instance) =>
    <String, dynamic>{'items': instance.items.map((e) => e.toJson()).toList()};

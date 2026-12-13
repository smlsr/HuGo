// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'research_bundle_list.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ResearchBundleListCWProxy {
  ResearchBundleList items(List<ResearchBundle> items);

  ResearchBundleList nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ResearchBundleList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ResearchBundleList(...).copyWith(id: 12, name: "My name")
  /// ````
  ResearchBundleList call({List<ResearchBundle> items, String? nextCursor});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfResearchBundleList.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfResearchBundleList.copyWith.fieldName(...)`
class _$ResearchBundleListCWProxyImpl implements _$ResearchBundleListCWProxy {
  const _$ResearchBundleListCWProxyImpl(this._value);

  final ResearchBundleList _value;

  @override
  ResearchBundleList items(List<ResearchBundle> items) => this(items: items);

  @override
  ResearchBundleList nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ResearchBundleList(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ResearchBundleList(...).copyWith(id: 12, name: "My name")
  /// ````
  ResearchBundleList call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return ResearchBundleList(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<ResearchBundle>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $ResearchBundleListCopyWith on ResearchBundleList {
  /// Returns a callable class that can be used as follows: `instanceOfResearchBundleList.copyWith(...)` or like so:`instanceOfResearchBundleList.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ResearchBundleListCWProxy get copyWith =>
      _$ResearchBundleListCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ResearchBundleList _$ResearchBundleListFromJson(Map<String, dynamic> json) =>
    $checkedCreate('ResearchBundleList', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['items']);
      final val = ResearchBundleList(
        items: $checkedConvert(
          'items',
          (v) => (v as List<dynamic>)
              .map((e) => ResearchBundle.fromJson(e as Map<String, dynamic>))
              .toList(),
        ),
        nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
      );
      return val;
    }, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$ResearchBundleListToJson(ResearchBundleList instance) =>
    <String, dynamic>{
      'items': instance.items.map((e) => e.toJson()).toList(),
      'next_cursor': ?instance.nextCursor,
    };

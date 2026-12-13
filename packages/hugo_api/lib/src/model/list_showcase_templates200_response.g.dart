// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'list_showcase_templates200_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ListShowcaseTemplates200ResponseCWProxy {
  ListShowcaseTemplates200Response items(List<ShowcaseTemplateSummary> items);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListShowcaseTemplates200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListShowcaseTemplates200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListShowcaseTemplates200Response call({List<ShowcaseTemplateSummary> items});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfListShowcaseTemplates200Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfListShowcaseTemplates200Response.copyWith.fieldName(...)`
class _$ListShowcaseTemplates200ResponseCWProxyImpl
    implements _$ListShowcaseTemplates200ResponseCWProxy {
  const _$ListShowcaseTemplates200ResponseCWProxyImpl(this._value);

  final ListShowcaseTemplates200Response _value;

  @override
  ListShowcaseTemplates200Response items(List<ShowcaseTemplateSummary> items) =>
      this(items: items);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListShowcaseTemplates200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListShowcaseTemplates200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListShowcaseTemplates200Response call({
    Object? items = const $CopyWithPlaceholder(),
  }) {
    return ListShowcaseTemplates200Response(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<ShowcaseTemplateSummary>,
    );
  }
}

extension $ListShowcaseTemplates200ResponseCopyWith
    on ListShowcaseTemplates200Response {
  /// Returns a callable class that can be used as follows: `instanceOfListShowcaseTemplates200Response.copyWith(...)` or like so:`instanceOfListShowcaseTemplates200Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ListShowcaseTemplates200ResponseCWProxy get copyWith =>
      _$ListShowcaseTemplates200ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ListShowcaseTemplates200Response _$ListShowcaseTemplates200ResponseFromJson(
  Map<String, dynamic> json,
) =>
    $checkedCreate('ListShowcaseTemplates200Response', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['items']);
      final val = ListShowcaseTemplates200Response(
        items: $checkedConvert(
          'items',
          (v) => (v as List<dynamic>)
              .map(
                (e) =>
                    ShowcaseTemplateSummary.fromJson(e as Map<String, dynamic>),
              )
              .toList(),
        ),
      );
      return val;
    });

Map<String, dynamic> _$ListShowcaseTemplates200ResponseToJson(
  ListShowcaseTemplates200Response instance,
) => <String, dynamic>{'items': instance.items.map((e) => e.toJson()).toList()};

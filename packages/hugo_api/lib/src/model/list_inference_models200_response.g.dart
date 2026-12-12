// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'list_inference_models200_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ListInferenceModels200ResponseCWProxy {
  ListInferenceModels200Response items(List<InferenceModel> items);

  ListInferenceModels200Response nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListInferenceModels200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListInferenceModels200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListInferenceModels200Response call({
    List<InferenceModel> items,
    String? nextCursor,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfListInferenceModels200Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfListInferenceModels200Response.copyWith.fieldName(...)`
class _$ListInferenceModels200ResponseCWProxyImpl
    implements _$ListInferenceModels200ResponseCWProxy {
  const _$ListInferenceModels200ResponseCWProxyImpl(this._value);

  final ListInferenceModels200Response _value;

  @override
  ListInferenceModels200Response items(List<InferenceModel> items) =>
      this(items: items);

  @override
  ListInferenceModels200Response nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListInferenceModels200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListInferenceModels200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListInferenceModels200Response call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return ListInferenceModels200Response(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<InferenceModel>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $ListInferenceModels200ResponseCopyWith
    on ListInferenceModels200Response {
  /// Returns a callable class that can be used as follows: `instanceOfListInferenceModels200Response.copyWith(...)` or like so:`instanceOfListInferenceModels200Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ListInferenceModels200ResponseCWProxy get copyWith =>
      _$ListInferenceModels200ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ListInferenceModels200Response _$ListInferenceModels200ResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'ListInferenceModels200Response',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['items']);
    final val = ListInferenceModels200Response(
      items: $checkedConvert(
        'items',
        (v) => (v as List<dynamic>)
            .map((e) => InferenceModel.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {'nextCursor': 'next_cursor'},
);

Map<String, dynamic> _$ListInferenceModels200ResponseToJson(
  ListInferenceModels200Response instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
};

// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'list_computer_processes200_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ListComputerProcesses200ResponseCWProxy {
  ListComputerProcesses200Response items(List<ComputerProcess> items);

  ListComputerProcesses200Response nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListComputerProcesses200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListComputerProcesses200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListComputerProcesses200Response call({
    List<ComputerProcess> items,
    String? nextCursor,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfListComputerProcesses200Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfListComputerProcesses200Response.copyWith.fieldName(...)`
class _$ListComputerProcesses200ResponseCWProxyImpl
    implements _$ListComputerProcesses200ResponseCWProxy {
  const _$ListComputerProcesses200ResponseCWProxyImpl(this._value);

  final ListComputerProcesses200Response _value;

  @override
  ListComputerProcesses200Response items(List<ComputerProcess> items) =>
      this(items: items);

  @override
  ListComputerProcesses200Response nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ListComputerProcesses200Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ListComputerProcesses200Response(...).copyWith(id: 12, name: "My name")
  /// ````
  ListComputerProcesses200Response call({
    Object? items = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return ListComputerProcesses200Response(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<ComputerProcess>,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $ListComputerProcesses200ResponseCopyWith
    on ListComputerProcesses200Response {
  /// Returns a callable class that can be used as follows: `instanceOfListComputerProcesses200Response.copyWith(...)` or like so:`instanceOfListComputerProcesses200Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ListComputerProcesses200ResponseCWProxy get copyWith =>
      _$ListComputerProcesses200ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ListComputerProcesses200Response _$ListComputerProcesses200ResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'ListComputerProcesses200Response',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['items']);
    final val = ListComputerProcesses200Response(
      items: $checkedConvert(
        'items',
        (v) => (v as List<dynamic>)
            .map((e) => ComputerProcess.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {'nextCursor': 'next_cursor'},
);

Map<String, dynamic> _$ListComputerProcesses200ResponseToJson(
  ListComputerProcesses200Response instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'next_cursor': ?instance.nextCursor,
};

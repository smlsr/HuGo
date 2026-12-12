// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'assignment_list_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$AssignmentListResponseCWProxy {
  AssignmentListResponse items(List<Assignment> items);

  AssignmentListResponse columns(AssignmentBoardColumns columns);

  AssignmentListResponse nextCursor(String? nextCursor);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AssignmentListResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AssignmentListResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  AssignmentListResponse call({
    List<Assignment> items,
    AssignmentBoardColumns columns,
    String? nextCursor,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfAssignmentListResponse.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfAssignmentListResponse.copyWith.fieldName(...)`
class _$AssignmentListResponseCWProxyImpl
    implements _$AssignmentListResponseCWProxy {
  const _$AssignmentListResponseCWProxyImpl(this._value);

  final AssignmentListResponse _value;

  @override
  AssignmentListResponse items(List<Assignment> items) => this(items: items);

  @override
  AssignmentListResponse columns(AssignmentBoardColumns columns) =>
      this(columns: columns);

  @override
  AssignmentListResponse nextCursor(String? nextCursor) =>
      this(nextCursor: nextCursor);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AssignmentListResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AssignmentListResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  AssignmentListResponse call({
    Object? items = const $CopyWithPlaceholder(),
    Object? columns = const $CopyWithPlaceholder(),
    Object? nextCursor = const $CopyWithPlaceholder(),
  }) {
    return AssignmentListResponse(
      items: items == const $CopyWithPlaceholder()
          ? _value.items
          // ignore: cast_nullable_to_non_nullable
          : items as List<Assignment>,
      columns: columns == const $CopyWithPlaceholder()
          ? _value.columns
          // ignore: cast_nullable_to_non_nullable
          : columns as AssignmentBoardColumns,
      nextCursor: nextCursor == const $CopyWithPlaceholder()
          ? _value.nextCursor
          // ignore: cast_nullable_to_non_nullable
          : nextCursor as String?,
    );
  }
}

extension $AssignmentListResponseCopyWith on AssignmentListResponse {
  /// Returns a callable class that can be used as follows: `instanceOfAssignmentListResponse.copyWith(...)` or like so:`instanceOfAssignmentListResponse.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$AssignmentListResponseCWProxy get copyWith =>
      _$AssignmentListResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

AssignmentListResponse _$AssignmentListResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('AssignmentListResponse', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['items', 'columns']);
  final val = AssignmentListResponse(
    items: $checkedConvert(
      'items',
      (v) => (v as List<dynamic>)
          .map((e) => Assignment.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
    columns: $checkedConvert(
      'columns',
      (v) => AssignmentBoardColumns.fromJson(v as Map<String, dynamic>),
    ),
    nextCursor: $checkedConvert('next_cursor', (v) => v as String?),
  );
  return val;
}, fieldKeyMap: const {'nextCursor': 'next_cursor'});

Map<String, dynamic> _$AssignmentListResponseToJson(
  AssignmentListResponse instance,
) => <String, dynamic>{
  'items': instance.items.map((e) => e.toJson()).toList(),
  'columns': instance.columns.toJson(),
  'next_cursor': ?instance.nextCursor,
};

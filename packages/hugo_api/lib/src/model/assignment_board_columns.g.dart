// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'assignment_board_columns.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$AssignmentBoardColumnsCWProxy {
  AssignmentBoardColumns open(List<Assignment> open);

  AssignmentBoardColumns working(List<Assignment> working);

  AssignmentBoardColumns waiting(List<Assignment> waiting);

  AssignmentBoardColumns done(List<Assignment> done);

  AssignmentBoardColumns failed(List<Assignment> failed);

  AssignmentBoardColumns cancelled(List<Assignment> cancelled);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AssignmentBoardColumns(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AssignmentBoardColumns(...).copyWith(id: 12, name: "My name")
  /// ````
  AssignmentBoardColumns call({
    List<Assignment> open,
    List<Assignment> working,
    List<Assignment> waiting,
    List<Assignment> done,
    List<Assignment> failed,
    List<Assignment> cancelled,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfAssignmentBoardColumns.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfAssignmentBoardColumns.copyWith.fieldName(...)`
class _$AssignmentBoardColumnsCWProxyImpl
    implements _$AssignmentBoardColumnsCWProxy {
  const _$AssignmentBoardColumnsCWProxyImpl(this._value);

  final AssignmentBoardColumns _value;

  @override
  AssignmentBoardColumns open(List<Assignment> open) => this(open: open);

  @override
  AssignmentBoardColumns working(List<Assignment> working) =>
      this(working: working);

  @override
  AssignmentBoardColumns waiting(List<Assignment> waiting) =>
      this(waiting: waiting);

  @override
  AssignmentBoardColumns done(List<Assignment> done) => this(done: done);

  @override
  AssignmentBoardColumns failed(List<Assignment> failed) =>
      this(failed: failed);

  @override
  AssignmentBoardColumns cancelled(List<Assignment> cancelled) =>
      this(cancelled: cancelled);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AssignmentBoardColumns(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AssignmentBoardColumns(...).copyWith(id: 12, name: "My name")
  /// ````
  AssignmentBoardColumns call({
    Object? open = const $CopyWithPlaceholder(),
    Object? working = const $CopyWithPlaceholder(),
    Object? waiting = const $CopyWithPlaceholder(),
    Object? done = const $CopyWithPlaceholder(),
    Object? failed = const $CopyWithPlaceholder(),
    Object? cancelled = const $CopyWithPlaceholder(),
  }) {
    return AssignmentBoardColumns(
      open: open == const $CopyWithPlaceholder()
          ? _value.open
          // ignore: cast_nullable_to_non_nullable
          : open as List<Assignment>,
      working: working == const $CopyWithPlaceholder()
          ? _value.working
          // ignore: cast_nullable_to_non_nullable
          : working as List<Assignment>,
      waiting: waiting == const $CopyWithPlaceholder()
          ? _value.waiting
          // ignore: cast_nullable_to_non_nullable
          : waiting as List<Assignment>,
      done: done == const $CopyWithPlaceholder()
          ? _value.done
          // ignore: cast_nullable_to_non_nullable
          : done as List<Assignment>,
      failed: failed == const $CopyWithPlaceholder()
          ? _value.failed
          // ignore: cast_nullable_to_non_nullable
          : failed as List<Assignment>,
      cancelled: cancelled == const $CopyWithPlaceholder()
          ? _value.cancelled
          // ignore: cast_nullable_to_non_nullable
          : cancelled as List<Assignment>,
    );
  }
}

extension $AssignmentBoardColumnsCopyWith on AssignmentBoardColumns {
  /// Returns a callable class that can be used as follows: `instanceOfAssignmentBoardColumns.copyWith(...)` or like so:`instanceOfAssignmentBoardColumns.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$AssignmentBoardColumnsCWProxy get copyWith =>
      _$AssignmentBoardColumnsCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

AssignmentBoardColumns _$AssignmentBoardColumnsFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('AssignmentBoardColumns', json, ($checkedConvert) {
  $checkKeys(
    json,
    requiredKeys: const [
      'open',
      'working',
      'waiting',
      'done',
      'failed',
      'cancelled',
    ],
  );
  final val = AssignmentBoardColumns(
    open: $checkedConvert(
      'open',
      (v) => (v as List<dynamic>)
          .map((e) => Assignment.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
    working: $checkedConvert(
      'working',
      (v) => (v as List<dynamic>)
          .map((e) => Assignment.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
    waiting: $checkedConvert(
      'waiting',
      (v) => (v as List<dynamic>)
          .map((e) => Assignment.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
    done: $checkedConvert(
      'done',
      (v) => (v as List<dynamic>)
          .map((e) => Assignment.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
    failed: $checkedConvert(
      'failed',
      (v) => (v as List<dynamic>)
          .map((e) => Assignment.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
    cancelled: $checkedConvert(
      'cancelled',
      (v) => (v as List<dynamic>)
          .map((e) => Assignment.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
  );
  return val;
});

Map<String, dynamic> _$AssignmentBoardColumnsToJson(
  AssignmentBoardColumns instance,
) => <String, dynamic>{
  'open': instance.open.map((e) => e.toJson()).toList(),
  'working': instance.working.map((e) => e.toJson()).toList(),
  'waiting': instance.waiting.map((e) => e.toJson()).toList(),
  'done': instance.done.map((e) => e.toJson()).toList(),
  'failed': instance.failed.map((e) => e.toJson()).toList(),
  'cancelled': instance.cancelled.map((e) => e.toJson()).toList(),
};

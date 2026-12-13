// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'run_task_name_put_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$RunTaskNamePutRequestCWProxy {
  RunTaskNamePutRequest taskName(String taskName);

  RunTaskNamePutRequest taskSlug(String? taskSlug);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RunTaskNamePutRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RunTaskNamePutRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  RunTaskNamePutRequest call({String taskName, String? taskSlug});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfRunTaskNamePutRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfRunTaskNamePutRequest.copyWith.fieldName(...)`
class _$RunTaskNamePutRequestCWProxyImpl
    implements _$RunTaskNamePutRequestCWProxy {
  const _$RunTaskNamePutRequestCWProxyImpl(this._value);

  final RunTaskNamePutRequest _value;

  @override
  RunTaskNamePutRequest taskName(String taskName) => this(taskName: taskName);

  @override
  RunTaskNamePutRequest taskSlug(String? taskSlug) => this(taskSlug: taskSlug);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RunTaskNamePutRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RunTaskNamePutRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  RunTaskNamePutRequest call({
    Object? taskName = const $CopyWithPlaceholder(),
    Object? taskSlug = const $CopyWithPlaceholder(),
  }) {
    return RunTaskNamePutRequest(
      taskName: taskName == const $CopyWithPlaceholder()
          ? _value.taskName
          // ignore: cast_nullable_to_non_nullable
          : taskName as String,
      taskSlug: taskSlug == const $CopyWithPlaceholder()
          ? _value.taskSlug
          // ignore: cast_nullable_to_non_nullable
          : taskSlug as String?,
    );
  }
}

extension $RunTaskNamePutRequestCopyWith on RunTaskNamePutRequest {
  /// Returns a callable class that can be used as follows: `instanceOfRunTaskNamePutRequest.copyWith(...)` or like so:`instanceOfRunTaskNamePutRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$RunTaskNamePutRequestCWProxy get copyWith =>
      _$RunTaskNamePutRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

RunTaskNamePutRequest _$RunTaskNamePutRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'RunTaskNamePutRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['task_name']);
    final val = RunTaskNamePutRequest(
      taskName: $checkedConvert('task_name', (v) => v as String),
      taskSlug: $checkedConvert('task_slug', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {'taskName': 'task_name', 'taskSlug': 'task_slug'},
);

Map<String, dynamic> _$RunTaskNamePutRequestToJson(
  RunTaskNamePutRequest instance,
) => <String, dynamic>{
  'task_name': instance.taskName,
  'task_slug': ?instance.taskSlug,
};

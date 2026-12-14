// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'device_history_event.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$DeviceHistoryEventCWProxy {
  DeviceHistoryEvent id(String id);

  DeviceHistoryEvent at(DateTime at);

  DeviceHistoryEvent kind(DeviceHistoryEventKindEnum kind);

  DeviceHistoryEvent title(String title);

  DeviceHistoryEvent detail(String detail);

  DeviceHistoryEvent actorName(String? actorName);

  DeviceHistoryEvent actorEmail(String? actorEmail);

  DeviceHistoryEvent status(String status);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DeviceHistoryEvent(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DeviceHistoryEvent(...).copyWith(id: 12, name: "My name")
  /// ````
  DeviceHistoryEvent call({
    String id,
    DateTime at,
    DeviceHistoryEventKindEnum kind,
    String title,
    String detail,
    String? actorName,
    String? actorEmail,
    String status,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfDeviceHistoryEvent.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfDeviceHistoryEvent.copyWith.fieldName(...)`
class _$DeviceHistoryEventCWProxyImpl implements _$DeviceHistoryEventCWProxy {
  const _$DeviceHistoryEventCWProxyImpl(this._value);

  final DeviceHistoryEvent _value;

  @override
  DeviceHistoryEvent id(String id) => this(id: id);

  @override
  DeviceHistoryEvent at(DateTime at) => this(at: at);

  @override
  DeviceHistoryEvent kind(DeviceHistoryEventKindEnum kind) => this(kind: kind);

  @override
  DeviceHistoryEvent title(String title) => this(title: title);

  @override
  DeviceHistoryEvent detail(String detail) => this(detail: detail);

  @override
  DeviceHistoryEvent actorName(String? actorName) => this(actorName: actorName);

  @override
  DeviceHistoryEvent actorEmail(String? actorEmail) =>
      this(actorEmail: actorEmail);

  @override
  DeviceHistoryEvent status(String status) => this(status: status);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `DeviceHistoryEvent(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// DeviceHistoryEvent(...).copyWith(id: 12, name: "My name")
  /// ````
  DeviceHistoryEvent call({
    Object? id = const $CopyWithPlaceholder(),
    Object? at = const $CopyWithPlaceholder(),
    Object? kind = const $CopyWithPlaceholder(),
    Object? title = const $CopyWithPlaceholder(),
    Object? detail = const $CopyWithPlaceholder(),
    Object? actorName = const $CopyWithPlaceholder(),
    Object? actorEmail = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
  }) {
    return DeviceHistoryEvent(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      at: at == const $CopyWithPlaceholder()
          ? _value.at
          // ignore: cast_nullable_to_non_nullable
          : at as DateTime,
      kind: kind == const $CopyWithPlaceholder()
          ? _value.kind
          // ignore: cast_nullable_to_non_nullable
          : kind as DeviceHistoryEventKindEnum,
      title: title == const $CopyWithPlaceholder()
          ? _value.title
          // ignore: cast_nullable_to_non_nullable
          : title as String,
      detail: detail == const $CopyWithPlaceholder()
          ? _value.detail
          // ignore: cast_nullable_to_non_nullable
          : detail as String,
      actorName: actorName == const $CopyWithPlaceholder()
          ? _value.actorName
          // ignore: cast_nullable_to_non_nullable
          : actorName as String?,
      actorEmail: actorEmail == const $CopyWithPlaceholder()
          ? _value.actorEmail
          // ignore: cast_nullable_to_non_nullable
          : actorEmail as String?,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as String,
    );
  }
}

extension $DeviceHistoryEventCopyWith on DeviceHistoryEvent {
  /// Returns a callable class that can be used as follows: `instanceOfDeviceHistoryEvent.copyWith(...)` or like so:`instanceOfDeviceHistoryEvent.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$DeviceHistoryEventCWProxy get copyWith =>
      _$DeviceHistoryEventCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

DeviceHistoryEvent _$DeviceHistoryEventFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'DeviceHistoryEvent',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const ['id', 'at', 'kind', 'title', 'detail', 'status'],
        );
        final val = DeviceHistoryEvent(
          id: $checkedConvert('id', (v) => v as String),
          at: $checkedConvert('at', (v) => DateTime.parse(v as String)),
          kind: $checkedConvert(
            'kind',
            (v) => $enumDecode(_$DeviceHistoryEventKindEnumEnumMap, v),
          ),
          title: $checkedConvert('title', (v) => v as String),
          detail: $checkedConvert('detail', (v) => v as String),
          actorName: $checkedConvert('actor_name', (v) => v as String?),
          actorEmail: $checkedConvert('actor_email', (v) => v as String?),
          status: $checkedConvert('status', (v) => v as String),
        );
        return val;
      },
      fieldKeyMap: const {
        'actorName': 'actor_name',
        'actorEmail': 'actor_email',
      },
    );

Map<String, dynamic> _$DeviceHistoryEventToJson(DeviceHistoryEvent instance) =>
    <String, dynamic>{
      'id': instance.id,
      'at': instance.at.toIso8601String(),
      'kind': _$DeviceHistoryEventKindEnumEnumMap[instance.kind]!,
      'title': instance.title,
      'detail': instance.detail,
      'actor_name': ?instance.actorName,
      'actor_email': ?instance.actorEmail,
      'status': instance.status,
    };

const _$DeviceHistoryEventKindEnumEnumMap = {
  DeviceHistoryEventKindEnum.taskRun: 'task_run',
  DeviceHistoryEventKindEnum.heartbeat: 'heartbeat',
  DeviceHistoryEventKindEnum.lifecycle: 'lifecycle',
  DeviceHistoryEventKindEnum.budget: 'budget',
};

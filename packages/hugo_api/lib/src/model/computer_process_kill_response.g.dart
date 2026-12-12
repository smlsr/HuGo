// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'computer_process_kill_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ComputerProcessKillResponseCWProxy {
  ComputerProcessKillResponse computerId(String computerId);

  ComputerProcessKillResponse pid(int pid);

  ComputerProcessKillResponse signal(String signal);

  ComputerProcessKillResponse killed(bool killed);

  ComputerProcessKillResponse auditEventId(String? auditEventId);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ComputerProcessKillResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ComputerProcessKillResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  ComputerProcessKillResponse call({
    String computerId,
    int pid,
    String signal,
    bool killed,
    String? auditEventId,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfComputerProcessKillResponse.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfComputerProcessKillResponse.copyWith.fieldName(...)`
class _$ComputerProcessKillResponseCWProxyImpl
    implements _$ComputerProcessKillResponseCWProxy {
  const _$ComputerProcessKillResponseCWProxyImpl(this._value);

  final ComputerProcessKillResponse _value;

  @override
  ComputerProcessKillResponse computerId(String computerId) =>
      this(computerId: computerId);

  @override
  ComputerProcessKillResponse pid(int pid) => this(pid: pid);

  @override
  ComputerProcessKillResponse signal(String signal) => this(signal: signal);

  @override
  ComputerProcessKillResponse killed(bool killed) => this(killed: killed);

  @override
  ComputerProcessKillResponse auditEventId(String? auditEventId) =>
      this(auditEventId: auditEventId);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ComputerProcessKillResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ComputerProcessKillResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  ComputerProcessKillResponse call({
    Object? computerId = const $CopyWithPlaceholder(),
    Object? pid = const $CopyWithPlaceholder(),
    Object? signal = const $CopyWithPlaceholder(),
    Object? killed = const $CopyWithPlaceholder(),
    Object? auditEventId = const $CopyWithPlaceholder(),
  }) {
    return ComputerProcessKillResponse(
      computerId: computerId == const $CopyWithPlaceholder()
          ? _value.computerId
          // ignore: cast_nullable_to_non_nullable
          : computerId as String,
      pid: pid == const $CopyWithPlaceholder()
          ? _value.pid
          // ignore: cast_nullable_to_non_nullable
          : pid as int,
      signal: signal == const $CopyWithPlaceholder()
          ? _value.signal
          // ignore: cast_nullable_to_non_nullable
          : signal as String,
      killed: killed == const $CopyWithPlaceholder()
          ? _value.killed
          // ignore: cast_nullable_to_non_nullable
          : killed as bool,
      auditEventId: auditEventId == const $CopyWithPlaceholder()
          ? _value.auditEventId
          // ignore: cast_nullable_to_non_nullable
          : auditEventId as String?,
    );
  }
}

extension $ComputerProcessKillResponseCopyWith on ComputerProcessKillResponse {
  /// Returns a callable class that can be used as follows: `instanceOfComputerProcessKillResponse.copyWith(...)` or like so:`instanceOfComputerProcessKillResponse.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ComputerProcessKillResponseCWProxy get copyWith =>
      _$ComputerProcessKillResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ComputerProcessKillResponse _$ComputerProcessKillResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'ComputerProcessKillResponse',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const ['computer_id', 'pid', 'signal', 'killed'],
    );
    final val = ComputerProcessKillResponse(
      computerId: $checkedConvert('computer_id', (v) => v as String),
      pid: $checkedConvert('pid', (v) => (v as num).toInt()),
      signal: $checkedConvert('signal', (v) => v as String),
      killed: $checkedConvert('killed', (v) => v as bool),
      auditEventId: $checkedConvert('audit_event_id', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'computerId': 'computer_id',
    'auditEventId': 'audit_event_id',
  },
);

Map<String, dynamic> _$ComputerProcessKillResponseToJson(
  ComputerProcessKillResponse instance,
) => <String, dynamic>{
  'computer_id': instance.computerId,
  'pid': instance.pid,
  'signal': instance.signal,
  'killed': instance.killed,
  'audit_event_id': ?instance.auditEventId,
};

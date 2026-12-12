// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'kill_computer_process_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$KillComputerProcessRequestCWProxy {
  KillComputerProcessRequest signal(
    KillComputerProcessRequestSignalEnum? signal,
  );

  KillComputerProcessRequest reason(String? reason);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `KillComputerProcessRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// KillComputerProcessRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  KillComputerProcessRequest call({
    KillComputerProcessRequestSignalEnum? signal,
    String? reason,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfKillComputerProcessRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfKillComputerProcessRequest.copyWith.fieldName(...)`
class _$KillComputerProcessRequestCWProxyImpl
    implements _$KillComputerProcessRequestCWProxy {
  const _$KillComputerProcessRequestCWProxyImpl(this._value);

  final KillComputerProcessRequest _value;

  @override
  KillComputerProcessRequest signal(
    KillComputerProcessRequestSignalEnum? signal,
  ) => this(signal: signal);

  @override
  KillComputerProcessRequest reason(String? reason) => this(reason: reason);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `KillComputerProcessRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// KillComputerProcessRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  KillComputerProcessRequest call({
    Object? signal = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
  }) {
    return KillComputerProcessRequest(
      signal: signal == const $CopyWithPlaceholder()
          ? _value.signal
          // ignore: cast_nullable_to_non_nullable
          : signal as KillComputerProcessRequestSignalEnum?,
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String?,
    );
  }
}

extension $KillComputerProcessRequestCopyWith on KillComputerProcessRequest {
  /// Returns a callable class that can be used as follows: `instanceOfKillComputerProcessRequest.copyWith(...)` or like so:`instanceOfKillComputerProcessRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$KillComputerProcessRequestCWProxy get copyWith =>
      _$KillComputerProcessRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

KillComputerProcessRequest _$KillComputerProcessRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('KillComputerProcessRequest', json, ($checkedConvert) {
  final val = KillComputerProcessRequest(
    signal: $checkedConvert(
      'signal',
      (v) =>
          $enumDecodeNullable(_$KillComputerProcessRequestSignalEnumEnumMap, v),
    ),
    reason: $checkedConvert('reason', (v) => v as String?),
  );
  return val;
});

Map<String, dynamic> _$KillComputerProcessRequestToJson(
  KillComputerProcessRequest instance,
) => <String, dynamic>{
  'signal': ?_$KillComputerProcessRequestSignalEnumEnumMap[instance.signal],
  'reason': ?instance.reason,
};

const _$KillComputerProcessRequestSignalEnumEnumMap = {
  KillComputerProcessRequestSignalEnum.TERM: 'TERM',
  KillComputerProcessRequestSignalEnum.KILL: 'KILL',
  KillComputerProcessRequestSignalEnum.INT: 'INT',
  KillComputerProcessRequestSignalEnum.HUP: 'HUP',
};

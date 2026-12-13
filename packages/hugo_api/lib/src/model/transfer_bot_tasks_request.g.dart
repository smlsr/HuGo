// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'transfer_bot_tasks_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$TransferBotTasksRequestCWProxy {
  TransferBotTasksRequest targetPlacement(RunTransferPlacement targetPlacement);

  TransferBotTasksRequest targetDeviceId(String? targetDeviceId);

  TransferBotTasksRequest mode(RunTransferMode mode);

  TransferBotTasksRequest reason(String? reason);

  TransferBotTasksRequest pinPlacement(bool? pinPlacement);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TransferBotTasksRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TransferBotTasksRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  TransferBotTasksRequest call({
    RunTransferPlacement targetPlacement,
    String? targetDeviceId,
    RunTransferMode mode,
    String? reason,
    bool? pinPlacement,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfTransferBotTasksRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfTransferBotTasksRequest.copyWith.fieldName(...)`
class _$TransferBotTasksRequestCWProxyImpl
    implements _$TransferBotTasksRequestCWProxy {
  const _$TransferBotTasksRequestCWProxyImpl(this._value);

  final TransferBotTasksRequest _value;

  @override
  TransferBotTasksRequest targetPlacement(
    RunTransferPlacement targetPlacement,
  ) => this(targetPlacement: targetPlacement);

  @override
  TransferBotTasksRequest targetDeviceId(String? targetDeviceId) =>
      this(targetDeviceId: targetDeviceId);

  @override
  TransferBotTasksRequest mode(RunTransferMode mode) => this(mode: mode);

  @override
  TransferBotTasksRequest reason(String? reason) => this(reason: reason);

  @override
  TransferBotTasksRequest pinPlacement(bool? pinPlacement) =>
      this(pinPlacement: pinPlacement);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `TransferBotTasksRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// TransferBotTasksRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  TransferBotTasksRequest call({
    Object? targetPlacement = const $CopyWithPlaceholder(),
    Object? targetDeviceId = const $CopyWithPlaceholder(),
    Object? mode = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
    Object? pinPlacement = const $CopyWithPlaceholder(),
  }) {
    return TransferBotTasksRequest(
      targetPlacement: targetPlacement == const $CopyWithPlaceholder()
          ? _value.targetPlacement
          // ignore: cast_nullable_to_non_nullable
          : targetPlacement as RunTransferPlacement,
      targetDeviceId: targetDeviceId == const $CopyWithPlaceholder()
          ? _value.targetDeviceId
          // ignore: cast_nullable_to_non_nullable
          : targetDeviceId as String?,
      mode: mode == const $CopyWithPlaceholder()
          ? _value.mode
          // ignore: cast_nullable_to_non_nullable
          : mode as RunTransferMode,
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String?,
      pinPlacement: pinPlacement == const $CopyWithPlaceholder()
          ? _value.pinPlacement
          // ignore: cast_nullable_to_non_nullable
          : pinPlacement as bool?,
    );
  }
}

extension $TransferBotTasksRequestCopyWith on TransferBotTasksRequest {
  /// Returns a callable class that can be used as follows: `instanceOfTransferBotTasksRequest.copyWith(...)` or like so:`instanceOfTransferBotTasksRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$TransferBotTasksRequestCWProxy get copyWith =>
      _$TransferBotTasksRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

TransferBotTasksRequest _$TransferBotTasksRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'TransferBotTasksRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['target_placement', 'mode']);
    final val = TransferBotTasksRequest(
      targetPlacement: $checkedConvert(
        'target_placement',
        (v) => $enumDecode(_$RunTransferPlacementEnumMap, v),
      ),
      targetDeviceId: $checkedConvert('target_device_id', (v) => v as String?),
      mode: $checkedConvert(
        'mode',
        (v) => $enumDecode(_$RunTransferModeEnumMap, v),
      ),
      reason: $checkedConvert('reason', (v) => v as String?),
      pinPlacement: $checkedConvert('pin_placement', (v) => v as bool?),
    );
    return val;
  },
  fieldKeyMap: const {
    'targetPlacement': 'target_placement',
    'targetDeviceId': 'target_device_id',
    'pinPlacement': 'pin_placement',
  },
);

Map<String, dynamic> _$TransferBotTasksRequestToJson(
  TransferBotTasksRequest instance,
) => <String, dynamic>{
  'target_placement': _$RunTransferPlacementEnumMap[instance.targetPlacement]!,
  'target_device_id': ?instance.targetDeviceId,
  'mode': _$RunTransferModeEnumMap[instance.mode]!,
  'reason': ?instance.reason,
  'pin_placement': ?instance.pinPlacement,
};

const _$RunTransferPlacementEnumMap = {
  RunTransferPlacement.host: 'host',
  RunTransferPlacement.companion: 'companion',
};

const _$RunTransferModeEnumMap = {
  RunTransferMode.checkpoint: 'checkpoint',
  RunTransferMode.live: 'live',
};

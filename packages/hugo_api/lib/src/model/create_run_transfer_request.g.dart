// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'create_run_transfer_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$CreateRunTransferRequestCWProxy {
  CreateRunTransferRequest targetPlacement(
    RunTransferPlacement targetPlacement,
  );

  CreateRunTransferRequest targetDeviceId(String? targetDeviceId);

  CreateRunTransferRequest mode(RunTransferMode mode);

  CreateRunTransferRequest reason(String? reason);

  CreateRunTransferRequest includeWorkspace(bool? includeWorkspace);

  CreateRunTransferRequest includeKv(bool? includeKv);

  CreateRunTransferRequest pinPlacement(bool? pinPlacement);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CreateRunTransferRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CreateRunTransferRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CreateRunTransferRequest call({
    RunTransferPlacement targetPlacement,
    String? targetDeviceId,
    RunTransferMode mode,
    String? reason,
    bool? includeWorkspace,
    bool? includeKv,
    bool? pinPlacement,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfCreateRunTransferRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfCreateRunTransferRequest.copyWith.fieldName(...)`
class _$CreateRunTransferRequestCWProxyImpl
    implements _$CreateRunTransferRequestCWProxy {
  const _$CreateRunTransferRequestCWProxyImpl(this._value);

  final CreateRunTransferRequest _value;

  @override
  CreateRunTransferRequest targetPlacement(
    RunTransferPlacement targetPlacement,
  ) => this(targetPlacement: targetPlacement);

  @override
  CreateRunTransferRequest targetDeviceId(String? targetDeviceId) =>
      this(targetDeviceId: targetDeviceId);

  @override
  CreateRunTransferRequest mode(RunTransferMode mode) => this(mode: mode);

  @override
  CreateRunTransferRequest reason(String? reason) => this(reason: reason);

  @override
  CreateRunTransferRequest includeWorkspace(bool? includeWorkspace) =>
      this(includeWorkspace: includeWorkspace);

  @override
  CreateRunTransferRequest includeKv(bool? includeKv) =>
      this(includeKv: includeKv);

  @override
  CreateRunTransferRequest pinPlacement(bool? pinPlacement) =>
      this(pinPlacement: pinPlacement);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CreateRunTransferRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CreateRunTransferRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CreateRunTransferRequest call({
    Object? targetPlacement = const $CopyWithPlaceholder(),
    Object? targetDeviceId = const $CopyWithPlaceholder(),
    Object? mode = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
    Object? includeWorkspace = const $CopyWithPlaceholder(),
    Object? includeKv = const $CopyWithPlaceholder(),
    Object? pinPlacement = const $CopyWithPlaceholder(),
  }) {
    return CreateRunTransferRequest(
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
      includeWorkspace: includeWorkspace == const $CopyWithPlaceholder()
          ? _value.includeWorkspace
          // ignore: cast_nullable_to_non_nullable
          : includeWorkspace as bool?,
      includeKv: includeKv == const $CopyWithPlaceholder()
          ? _value.includeKv
          // ignore: cast_nullable_to_non_nullable
          : includeKv as bool?,
      pinPlacement: pinPlacement == const $CopyWithPlaceholder()
          ? _value.pinPlacement
          // ignore: cast_nullable_to_non_nullable
          : pinPlacement as bool?,
    );
  }
}

extension $CreateRunTransferRequestCopyWith on CreateRunTransferRequest {
  /// Returns a callable class that can be used as follows: `instanceOfCreateRunTransferRequest.copyWith(...)` or like so:`instanceOfCreateRunTransferRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$CreateRunTransferRequestCWProxy get copyWith =>
      _$CreateRunTransferRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

CreateRunTransferRequest _$CreateRunTransferRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'CreateRunTransferRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['target_placement', 'mode']);
    final val = CreateRunTransferRequest(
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
      includeWorkspace: $checkedConvert('include_workspace', (v) => v as bool?),
      includeKv: $checkedConvert('include_kv', (v) => v as bool?),
      pinPlacement: $checkedConvert('pin_placement', (v) => v as bool?),
    );
    return val;
  },
  fieldKeyMap: const {
    'targetPlacement': 'target_placement',
    'targetDeviceId': 'target_device_id',
    'includeWorkspace': 'include_workspace',
    'includeKv': 'include_kv',
    'pinPlacement': 'pin_placement',
  },
);

Map<String, dynamic> _$CreateRunTransferRequestToJson(
  CreateRunTransferRequest instance,
) => <String, dynamic>{
  'target_placement': _$RunTransferPlacementEnumMap[instance.targetPlacement]!,
  'target_device_id': ?instance.targetDeviceId,
  'mode': _$RunTransferModeEnumMap[instance.mode]!,
  'reason': ?instance.reason,
  'include_workspace': ?instance.includeWorkspace,
  'include_kv': ?instance.includeKv,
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

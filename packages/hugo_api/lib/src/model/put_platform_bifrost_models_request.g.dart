// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'put_platform_bifrost_models_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PutPlatformBifrostModelsRequestCWProxy {
  PutPlatformBifrostModelsRequest enabledModels(List<String> enabledModels);

  PutPlatformBifrostModelsRequest reason(String? reason);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutPlatformBifrostModelsRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutPlatformBifrostModelsRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutPlatformBifrostModelsRequest call({
    List<String> enabledModels,
    String? reason,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPutPlatformBifrostModelsRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPutPlatformBifrostModelsRequest.copyWith.fieldName(...)`
class _$PutPlatformBifrostModelsRequestCWProxyImpl
    implements _$PutPlatformBifrostModelsRequestCWProxy {
  const _$PutPlatformBifrostModelsRequestCWProxyImpl(this._value);

  final PutPlatformBifrostModelsRequest _value;

  @override
  PutPlatformBifrostModelsRequest enabledModels(List<String> enabledModels) =>
      this(enabledModels: enabledModels);

  @override
  PutPlatformBifrostModelsRequest reason(String? reason) =>
      this(reason: reason);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutPlatformBifrostModelsRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutPlatformBifrostModelsRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutPlatformBifrostModelsRequest call({
    Object? enabledModels = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
  }) {
    return PutPlatformBifrostModelsRequest(
      enabledModels: enabledModels == const $CopyWithPlaceholder()
          ? _value.enabledModels
          // ignore: cast_nullable_to_non_nullable
          : enabledModels as List<String>,
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String?,
    );
  }
}

extension $PutPlatformBifrostModelsRequestCopyWith
    on PutPlatformBifrostModelsRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPutPlatformBifrostModelsRequest.copyWith(...)` or like so:`instanceOfPutPlatformBifrostModelsRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PutPlatformBifrostModelsRequestCWProxy get copyWith =>
      _$PutPlatformBifrostModelsRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PutPlatformBifrostModelsRequest _$PutPlatformBifrostModelsRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PutPlatformBifrostModelsRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['enabled_models']);
    final val = PutPlatformBifrostModelsRequest(
      enabledModels: $checkedConvert(
        'enabled_models',
        (v) => (v as List<dynamic>).map((e) => e as String).toList(),
      ),
      reason: $checkedConvert('reason', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {'enabledModels': 'enabled_models'},
);

Map<String, dynamic> _$PutPlatformBifrostModelsRequestToJson(
  PutPlatformBifrostModelsRequest instance,
) => <String, dynamic>{
  'enabled_models': instance.enabledModels,
  'reason': ?instance.reason,
};

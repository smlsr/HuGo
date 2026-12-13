// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'put_credential_grants_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PutCredentialGrantsRequestCWProxy {
  PutCredentialGrantsRequest allowedBotIds(List<String> allowedBotIds);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutCredentialGrantsRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutCredentialGrantsRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutCredentialGrantsRequest call({List<String> allowedBotIds});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPutCredentialGrantsRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPutCredentialGrantsRequest.copyWith.fieldName(...)`
class _$PutCredentialGrantsRequestCWProxyImpl
    implements _$PutCredentialGrantsRequestCWProxy {
  const _$PutCredentialGrantsRequestCWProxyImpl(this._value);

  final PutCredentialGrantsRequest _value;

  @override
  PutCredentialGrantsRequest allowedBotIds(List<String> allowedBotIds) =>
      this(allowedBotIds: allowedBotIds);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutCredentialGrantsRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutCredentialGrantsRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutCredentialGrantsRequest call({
    Object? allowedBotIds = const $CopyWithPlaceholder(),
  }) {
    return PutCredentialGrantsRequest(
      allowedBotIds: allowedBotIds == const $CopyWithPlaceholder()
          ? _value.allowedBotIds
          // ignore: cast_nullable_to_non_nullable
          : allowedBotIds as List<String>,
    );
  }
}

extension $PutCredentialGrantsRequestCopyWith on PutCredentialGrantsRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPutCredentialGrantsRequest.copyWith(...)` or like so:`instanceOfPutCredentialGrantsRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PutCredentialGrantsRequestCWProxy get copyWith =>
      _$PutCredentialGrantsRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PutCredentialGrantsRequest _$PutCredentialGrantsRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PutCredentialGrantsRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['allowed_bot_ids']);
    final val = PutCredentialGrantsRequest(
      allowedBotIds: $checkedConvert(
        'allowed_bot_ids',
        (v) => (v as List<dynamic>).map((e) => e as String).toList(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {'allowedBotIds': 'allowed_bot_ids'},
);

Map<String, dynamic> _$PutCredentialGrantsRequestToJson(
  PutCredentialGrantsRequest instance,
) => <String, dynamic>{'allowed_bot_ids': instance.allowedBotIds};

// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'app_auth_handoff_exchange_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$AppAuthHandoffExchangeRequestCWProxy {
  AppAuthHandoffExchangeRequest handoffId(String handoffId);

  AppAuthHandoffExchangeRequest exchangeCode(String exchangeCode);

  AppAuthHandoffExchangeRequest codeVerifier(String codeVerifier);

  AppAuthHandoffExchangeRequest state(String state);

  AppAuthHandoffExchangeRequest handoffKey(String handoffKey);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AppAuthHandoffExchangeRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AppAuthHandoffExchangeRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  AppAuthHandoffExchangeRequest call({
    String handoffId,
    String exchangeCode,
    String codeVerifier,
    String state,
    String handoffKey,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfAppAuthHandoffExchangeRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfAppAuthHandoffExchangeRequest.copyWith.fieldName(...)`
class _$AppAuthHandoffExchangeRequestCWProxyImpl
    implements _$AppAuthHandoffExchangeRequestCWProxy {
  const _$AppAuthHandoffExchangeRequestCWProxyImpl(this._value);

  final AppAuthHandoffExchangeRequest _value;

  @override
  AppAuthHandoffExchangeRequest handoffId(String handoffId) =>
      this(handoffId: handoffId);

  @override
  AppAuthHandoffExchangeRequest exchangeCode(String exchangeCode) =>
      this(exchangeCode: exchangeCode);

  @override
  AppAuthHandoffExchangeRequest codeVerifier(String codeVerifier) =>
      this(codeVerifier: codeVerifier);

  @override
  AppAuthHandoffExchangeRequest state(String state) => this(state: state);

  @override
  AppAuthHandoffExchangeRequest handoffKey(String handoffKey) =>
      this(handoffKey: handoffKey);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AppAuthHandoffExchangeRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AppAuthHandoffExchangeRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  AppAuthHandoffExchangeRequest call({
    Object? handoffId = const $CopyWithPlaceholder(),
    Object? exchangeCode = const $CopyWithPlaceholder(),
    Object? codeVerifier = const $CopyWithPlaceholder(),
    Object? state = const $CopyWithPlaceholder(),
    Object? handoffKey = const $CopyWithPlaceholder(),
  }) {
    return AppAuthHandoffExchangeRequest(
      handoffId: handoffId == const $CopyWithPlaceholder()
          ? _value.handoffId
          // ignore: cast_nullable_to_non_nullable
          : handoffId as String,
      exchangeCode: exchangeCode == const $CopyWithPlaceholder()
          ? _value.exchangeCode
          // ignore: cast_nullable_to_non_nullable
          : exchangeCode as String,
      codeVerifier: codeVerifier == const $CopyWithPlaceholder()
          ? _value.codeVerifier
          // ignore: cast_nullable_to_non_nullable
          : codeVerifier as String,
      state: state == const $CopyWithPlaceholder()
          ? _value.state
          // ignore: cast_nullable_to_non_nullable
          : state as String,
      handoffKey: handoffKey == const $CopyWithPlaceholder()
          ? _value.handoffKey
          // ignore: cast_nullable_to_non_nullable
          : handoffKey as String,
    );
  }
}

extension $AppAuthHandoffExchangeRequestCopyWith
    on AppAuthHandoffExchangeRequest {
  /// Returns a callable class that can be used as follows: `instanceOfAppAuthHandoffExchangeRequest.copyWith(...)` or like so:`instanceOfAppAuthHandoffExchangeRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$AppAuthHandoffExchangeRequestCWProxy get copyWith =>
      _$AppAuthHandoffExchangeRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

AppAuthHandoffExchangeRequest _$AppAuthHandoffExchangeRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'AppAuthHandoffExchangeRequest',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'handoff_id',
        'exchange_code',
        'code_verifier',
        'state',
        'handoff_key',
      ],
    );
    final val = AppAuthHandoffExchangeRequest(
      handoffId: $checkedConvert('handoff_id', (v) => v as String),
      exchangeCode: $checkedConvert('exchange_code', (v) => v as String),
      codeVerifier: $checkedConvert('code_verifier', (v) => v as String),
      state: $checkedConvert('state', (v) => v as String),
      handoffKey: $checkedConvert('handoff_key', (v) => v as String),
    );
    return val;
  },
  fieldKeyMap: const {
    'handoffId': 'handoff_id',
    'exchangeCode': 'exchange_code',
    'codeVerifier': 'code_verifier',
    'handoffKey': 'handoff_key',
  },
);

Map<String, dynamic> _$AppAuthHandoffExchangeRequestToJson(
  AppAuthHandoffExchangeRequest instance,
) => <String, dynamic>{
  'handoff_id': instance.handoffId,
  'exchange_code': instance.exchangeCode,
  'code_verifier': instance.codeVerifier,
  'state': instance.state,
  'handoff_key': instance.handoffKey,
};

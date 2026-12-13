// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'bot_identity_put_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BotIdentityPutRequestCWProxy {
  BotIdentityPutRequest handle(String handle);

  BotIdentityPutRequest peerCard(String? peerCard);

  BotIdentityPutRequest timezone(String? timezone);

  BotIdentityPutRequest expectedVersion(int? expectedVersion);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BotIdentityPutRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BotIdentityPutRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  BotIdentityPutRequest call({
    String handle,
    String? peerCard,
    String? timezone,
    int? expectedVersion,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBotIdentityPutRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBotIdentityPutRequest.copyWith.fieldName(...)`
class _$BotIdentityPutRequestCWProxyImpl
    implements _$BotIdentityPutRequestCWProxy {
  const _$BotIdentityPutRequestCWProxyImpl(this._value);

  final BotIdentityPutRequest _value;

  @override
  BotIdentityPutRequest handle(String handle) => this(handle: handle);

  @override
  BotIdentityPutRequest peerCard(String? peerCard) => this(peerCard: peerCard);

  @override
  BotIdentityPutRequest timezone(String? timezone) => this(timezone: timezone);

  @override
  BotIdentityPutRequest expectedVersion(int? expectedVersion) =>
      this(expectedVersion: expectedVersion);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BotIdentityPutRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BotIdentityPutRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  BotIdentityPutRequest call({
    Object? handle = const $CopyWithPlaceholder(),
    Object? peerCard = const $CopyWithPlaceholder(),
    Object? timezone = const $CopyWithPlaceholder(),
    Object? expectedVersion = const $CopyWithPlaceholder(),
  }) {
    return BotIdentityPutRequest(
      handle: handle == const $CopyWithPlaceholder()
          ? _value.handle
          // ignore: cast_nullable_to_non_nullable
          : handle as String,
      peerCard: peerCard == const $CopyWithPlaceholder()
          ? _value.peerCard
          // ignore: cast_nullable_to_non_nullable
          : peerCard as String?,
      timezone: timezone == const $CopyWithPlaceholder()
          ? _value.timezone
          // ignore: cast_nullable_to_non_nullable
          : timezone as String?,
      expectedVersion: expectedVersion == const $CopyWithPlaceholder()
          ? _value.expectedVersion
          // ignore: cast_nullable_to_non_nullable
          : expectedVersion as int?,
    );
  }
}

extension $BotIdentityPutRequestCopyWith on BotIdentityPutRequest {
  /// Returns a callable class that can be used as follows: `instanceOfBotIdentityPutRequest.copyWith(...)` or like so:`instanceOfBotIdentityPutRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BotIdentityPutRequestCWProxy get copyWith =>
      _$BotIdentityPutRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

BotIdentityPutRequest _$BotIdentityPutRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'BotIdentityPutRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['handle']);
    final val = BotIdentityPutRequest(
      handle: $checkedConvert('handle', (v) => v as String),
      peerCard: $checkedConvert('peer_card', (v) => v as String?),
      timezone: $checkedConvert('timezone', (v) => v as String?),
      expectedVersion: $checkedConvert(
        'expected_version',
        (v) => (v as num?)?.toInt(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'peerCard': 'peer_card',
    'expectedVersion': 'expected_version',
  },
);

Map<String, dynamic> _$BotIdentityPutRequestToJson(
  BotIdentityPutRequest instance,
) => <String, dynamic>{
  'handle': instance.handle,
  'peer_card': ?instance.peerCard,
  'timezone': ?instance.timezone,
  'expected_version': ?instance.expectedVersion,
};

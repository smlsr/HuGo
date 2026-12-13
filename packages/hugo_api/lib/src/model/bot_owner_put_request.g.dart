// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'bot_owner_put_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BotOwnerPutRequestCWProxy {
  BotOwnerPutRequest ownerUserId(String ownerUserId);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BotOwnerPutRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BotOwnerPutRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  BotOwnerPutRequest call({String ownerUserId});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBotOwnerPutRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBotOwnerPutRequest.copyWith.fieldName(...)`
class _$BotOwnerPutRequestCWProxyImpl implements _$BotOwnerPutRequestCWProxy {
  const _$BotOwnerPutRequestCWProxyImpl(this._value);

  final BotOwnerPutRequest _value;

  @override
  BotOwnerPutRequest ownerUserId(String ownerUserId) =>
      this(ownerUserId: ownerUserId);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BotOwnerPutRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BotOwnerPutRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  BotOwnerPutRequest call({
    Object? ownerUserId = const $CopyWithPlaceholder(),
  }) {
    return BotOwnerPutRequest(
      ownerUserId: ownerUserId == const $CopyWithPlaceholder()
          ? _value.ownerUserId
          // ignore: cast_nullable_to_non_nullable
          : ownerUserId as String,
    );
  }
}

extension $BotOwnerPutRequestCopyWith on BotOwnerPutRequest {
  /// Returns a callable class that can be used as follows: `instanceOfBotOwnerPutRequest.copyWith(...)` or like so:`instanceOfBotOwnerPutRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BotOwnerPutRequestCWProxy get copyWith =>
      _$BotOwnerPutRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

BotOwnerPutRequest _$BotOwnerPutRequestFromJson(Map<String, dynamic> json) =>
    $checkedCreate('BotOwnerPutRequest', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['owner_user_id']);
      final val = BotOwnerPutRequest(
        ownerUserId: $checkedConvert('owner_user_id', (v) => v as String),
      );
      return val;
    }, fieldKeyMap: const {'ownerUserId': 'owner_user_id'});

Map<String, dynamic> _$BotOwnerPutRequestToJson(BotOwnerPutRequest instance) =>
    <String, dynamic>{'owner_user_id': instance.ownerUserId};

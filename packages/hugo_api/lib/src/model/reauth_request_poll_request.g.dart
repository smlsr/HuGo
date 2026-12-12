// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'reauth_request_poll_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ReauthRequestPollRequestCWProxy {
  ReauthRequestPollRequest pollSecret(String pollSecret);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ReauthRequestPollRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ReauthRequestPollRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  ReauthRequestPollRequest call({String pollSecret});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfReauthRequestPollRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfReauthRequestPollRequest.copyWith.fieldName(...)`
class _$ReauthRequestPollRequestCWProxyImpl
    implements _$ReauthRequestPollRequestCWProxy {
  const _$ReauthRequestPollRequestCWProxyImpl(this._value);

  final ReauthRequestPollRequest _value;

  @override
  ReauthRequestPollRequest pollSecret(String pollSecret) =>
      this(pollSecret: pollSecret);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ReauthRequestPollRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ReauthRequestPollRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  ReauthRequestPollRequest call({
    Object? pollSecret = const $CopyWithPlaceholder(),
  }) {
    return ReauthRequestPollRequest(
      pollSecret: pollSecret == const $CopyWithPlaceholder()
          ? _value.pollSecret
          // ignore: cast_nullable_to_non_nullable
          : pollSecret as String,
    );
  }
}

extension $ReauthRequestPollRequestCopyWith on ReauthRequestPollRequest {
  /// Returns a callable class that can be used as follows: `instanceOfReauthRequestPollRequest.copyWith(...)` or like so:`instanceOfReauthRequestPollRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ReauthRequestPollRequestCWProxy get copyWith =>
      _$ReauthRequestPollRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ReauthRequestPollRequest _$ReauthRequestPollRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('ReauthRequestPollRequest', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['poll_secret']);
  final val = ReauthRequestPollRequest(
    pollSecret: $checkedConvert('poll_secret', (v) => v as String),
  );
  return val;
}, fieldKeyMap: const {'pollSecret': 'poll_secret'});

Map<String, dynamic> _$ReauthRequestPollRequestToJson(
  ReauthRequestPollRequest instance,
) => <String, dynamic>{'poll_secret': instance.pollSecret};

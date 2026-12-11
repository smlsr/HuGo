// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'sign_in_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$SignInRequestCWProxy {
  SignInRequest id(String? id);

  SignInRequest botId(String? botId);

  SignInRequest computerId(String? computerId);

  SignInRequest site(String? site);

  SignInRequest reason(String? reason);

  SignInRequest status(String? status);

  SignInRequest createdAt(DateTime? createdAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SignInRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SignInRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  SignInRequest call({
    String? id,
    String? botId,
    String? computerId,
    String? site,
    String? reason,
    String? status,
    DateTime? createdAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfSignInRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfSignInRequest.copyWith.fieldName(...)`
class _$SignInRequestCWProxyImpl implements _$SignInRequestCWProxy {
  const _$SignInRequestCWProxyImpl(this._value);

  final SignInRequest _value;

  @override
  SignInRequest id(String? id) => this(id: id);

  @override
  SignInRequest botId(String? botId) => this(botId: botId);

  @override
  SignInRequest computerId(String? computerId) => this(computerId: computerId);

  @override
  SignInRequest site(String? site) => this(site: site);

  @override
  SignInRequest reason(String? reason) => this(reason: reason);

  @override
  SignInRequest status(String? status) => this(status: status);

  @override
  SignInRequest createdAt(DateTime? createdAt) => this(createdAt: createdAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SignInRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SignInRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  SignInRequest call({
    Object? id = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? computerId = const $CopyWithPlaceholder(),
    Object? site = const $CopyWithPlaceholder(),
    Object? reason = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
  }) {
    return SignInRequest(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String?,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
      computerId: computerId == const $CopyWithPlaceholder()
          ? _value.computerId
          // ignore: cast_nullable_to_non_nullable
          : computerId as String?,
      site: site == const $CopyWithPlaceholder()
          ? _value.site
          // ignore: cast_nullable_to_non_nullable
          : site as String?,
      reason: reason == const $CopyWithPlaceholder()
          ? _value.reason
          // ignore: cast_nullable_to_non_nullable
          : reason as String?,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as String?,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime?,
    );
  }
}

extension $SignInRequestCopyWith on SignInRequest {
  /// Returns a callable class that can be used as follows: `instanceOfSignInRequest.copyWith(...)` or like so:`instanceOfSignInRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$SignInRequestCWProxy get copyWith => _$SignInRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

SignInRequest _$SignInRequestFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'SignInRequest',
      json,
      ($checkedConvert) {
        final val = SignInRequest(
          id: $checkedConvert('id', (v) => v as String?),
          botId: $checkedConvert('bot_id', (v) => v as String?),
          computerId: $checkedConvert('computer_id', (v) => v as String?),
          site: $checkedConvert('site', (v) => v as String?),
          reason: $checkedConvert('reason', (v) => v as String?),
          status: $checkedConvert('status', (v) => v as String?),
          createdAt: $checkedConvert(
            'created_at',
            (v) => v == null ? null : DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'botId': 'bot_id',
        'computerId': 'computer_id',
        'createdAt': 'created_at',
      },
    );

Map<String, dynamic> _$SignInRequestToJson(SignInRequest instance) =>
    <String, dynamic>{
      'id': ?instance.id,
      'bot_id': ?instance.botId,
      'computer_id': ?instance.computerId,
      'site': ?instance.site,
      'reason': ?instance.reason,
      'status': ?instance.status,
      'created_at': ?instance.createdAt?.toIso8601String(),
    };

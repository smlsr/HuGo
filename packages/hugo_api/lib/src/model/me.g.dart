// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'me.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$MeCWProxy {
  Me id(String id);

  Me userId(String userId);

  Me sub(String sub);

  Me email(String email);

  Me displayName(String? displayName);

  Me name(String? name);

  Me accountId(String accountId);

  Me accountSlug(String? accountSlug);

  Me acct(String acct);

  Me domain(String domain);

  Me sessionId(String? sessionId);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Me(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Me(...).copyWith(id: 12, name: "My name")
  /// ````
  Me call({
    String id,
    String userId,
    String sub,
    String email,
    String? displayName,
    String? name,
    String accountId,
    String? accountSlug,
    String acct,
    String domain,
    String? sessionId,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfMe.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfMe.copyWith.fieldName(...)`
class _$MeCWProxyImpl implements _$MeCWProxy {
  const _$MeCWProxyImpl(this._value);

  final Me _value;

  @override
  Me id(String id) => this(id: id);

  @override
  Me userId(String userId) => this(userId: userId);

  @override
  Me sub(String sub) => this(sub: sub);

  @override
  Me email(String email) => this(email: email);

  @override
  Me displayName(String? displayName) => this(displayName: displayName);

  @override
  Me name(String? name) => this(name: name);

  @override
  Me accountId(String accountId) => this(accountId: accountId);

  @override
  Me accountSlug(String? accountSlug) => this(accountSlug: accountSlug);

  @override
  Me acct(String acct) => this(acct: acct);

  @override
  Me domain(String domain) => this(domain: domain);

  @override
  Me sessionId(String? sessionId) => this(sessionId: sessionId);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Me(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Me(...).copyWith(id: 12, name: "My name")
  /// ````
  Me call({
    Object? id = const $CopyWithPlaceholder(),
    Object? userId = const $CopyWithPlaceholder(),
    Object? sub = const $CopyWithPlaceholder(),
    Object? email = const $CopyWithPlaceholder(),
    Object? displayName = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? accountId = const $CopyWithPlaceholder(),
    Object? accountSlug = const $CopyWithPlaceholder(),
    Object? acct = const $CopyWithPlaceholder(),
    Object? domain = const $CopyWithPlaceholder(),
    Object? sessionId = const $CopyWithPlaceholder(),
  }) {
    return Me(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      userId: userId == const $CopyWithPlaceholder()
          ? _value.userId
          // ignore: cast_nullable_to_non_nullable
          : userId as String,
      sub: sub == const $CopyWithPlaceholder()
          ? _value.sub
          // ignore: cast_nullable_to_non_nullable
          : sub as String,
      email: email == const $CopyWithPlaceholder()
          ? _value.email
          // ignore: cast_nullable_to_non_nullable
          : email as String,
      displayName: displayName == const $CopyWithPlaceholder()
          ? _value.displayName
          // ignore: cast_nullable_to_non_nullable
          : displayName as String?,
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String?,
      accountId: accountId == const $CopyWithPlaceholder()
          ? _value.accountId
          // ignore: cast_nullable_to_non_nullable
          : accountId as String,
      accountSlug: accountSlug == const $CopyWithPlaceholder()
          ? _value.accountSlug
          // ignore: cast_nullable_to_non_nullable
          : accountSlug as String?,
      acct: acct == const $CopyWithPlaceholder()
          ? _value.acct
          // ignore: cast_nullable_to_non_nullable
          : acct as String,
      domain: domain == const $CopyWithPlaceholder()
          ? _value.domain
          // ignore: cast_nullable_to_non_nullable
          : domain as String,
      sessionId: sessionId == const $CopyWithPlaceholder()
          ? _value.sessionId
          // ignore: cast_nullable_to_non_nullable
          : sessionId as String?,
    );
  }
}

extension $MeCopyWith on Me {
  /// Returns a callable class that can be used as follows: `instanceOfMe.copyWith(...)` or like so:`instanceOfMe.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$MeCWProxy get copyWith => _$MeCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

Me _$MeFromJson(Map<String, dynamic> json) => $checkedCreate(
  'Me',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'id',
        'user_id',
        'sub',
        'email',
        'account_id',
        'acct',
        'domain',
      ],
    );
    final val = Me(
      id: $checkedConvert('id', (v) => v as String),
      userId: $checkedConvert('user_id', (v) => v as String),
      sub: $checkedConvert('sub', (v) => v as String),
      email: $checkedConvert('email', (v) => v as String),
      displayName: $checkedConvert('display_name', (v) => v as String?),
      name: $checkedConvert('name', (v) => v as String?),
      accountId: $checkedConvert('account_id', (v) => v as String),
      accountSlug: $checkedConvert('account_slug', (v) => v as String?),
      acct: $checkedConvert('acct', (v) => v as String),
      domain: $checkedConvert('domain', (v) => v as String),
      sessionId: $checkedConvert('session_id', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'userId': 'user_id',
    'displayName': 'display_name',
    'accountId': 'account_id',
    'accountSlug': 'account_slug',
    'sessionId': 'session_id',
  },
);

Map<String, dynamic> _$MeToJson(Me instance) => <String, dynamic>{
  'id': instance.id,
  'user_id': instance.userId,
  'sub': instance.sub,
  'email': instance.email,
  'display_name': ?instance.displayName,
  'name': ?instance.name,
  'account_id': instance.accountId,
  'account_slug': ?instance.accountSlug,
  'acct': instance.acct,
  'domain': instance.domain,
  'session_id': ?instance.sessionId,
};

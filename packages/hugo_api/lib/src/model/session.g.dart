// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'session.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$SessionCWProxy {
  Session sessionId(String? sessionId);

  Session accessToken(String? accessToken);

  Session refreshToken(String? refreshToken);

  Session tokenType(String? tokenType);

  Session expiresIn(int? expiresIn);

  Session expiresAt(DateTime? expiresAt);

  Session accountId(String? accountId);

  Session accountSlug(String? accountSlug);

  Session userId(String? userId);

  Session email(String? email);

  Session displayName(String? displayName);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Session(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Session(...).copyWith(id: 12, name: "My name")
  /// ````
  Session call({
    String? sessionId,
    String? accessToken,
    String? refreshToken,
    String? tokenType,
    int? expiresIn,
    DateTime? expiresAt,
    String? accountId,
    String? accountSlug,
    String? userId,
    String? email,
    String? displayName,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfSession.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfSession.copyWith.fieldName(...)`
class _$SessionCWProxyImpl implements _$SessionCWProxy {
  const _$SessionCWProxyImpl(this._value);

  final Session _value;

  @override
  Session sessionId(String? sessionId) => this(sessionId: sessionId);

  @override
  Session accessToken(String? accessToken) => this(accessToken: accessToken);

  @override
  Session refreshToken(String? refreshToken) =>
      this(refreshToken: refreshToken);

  @override
  Session tokenType(String? tokenType) => this(tokenType: tokenType);

  @override
  Session expiresIn(int? expiresIn) => this(expiresIn: expiresIn);

  @override
  Session expiresAt(DateTime? expiresAt) => this(expiresAt: expiresAt);

  @override
  Session accountId(String? accountId) => this(accountId: accountId);

  @override
  Session accountSlug(String? accountSlug) => this(accountSlug: accountSlug);

  @override
  Session userId(String? userId) => this(userId: userId);

  @override
  Session email(String? email) => this(email: email);

  @override
  Session displayName(String? displayName) => this(displayName: displayName);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Session(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Session(...).copyWith(id: 12, name: "My name")
  /// ````
  Session call({
    Object? sessionId = const $CopyWithPlaceholder(),
    Object? accessToken = const $CopyWithPlaceholder(),
    Object? refreshToken = const $CopyWithPlaceholder(),
    Object? tokenType = const $CopyWithPlaceholder(),
    Object? expiresIn = const $CopyWithPlaceholder(),
    Object? expiresAt = const $CopyWithPlaceholder(),
    Object? accountId = const $CopyWithPlaceholder(),
    Object? accountSlug = const $CopyWithPlaceholder(),
    Object? userId = const $CopyWithPlaceholder(),
    Object? email = const $CopyWithPlaceholder(),
    Object? displayName = const $CopyWithPlaceholder(),
  }) {
    return Session(
      sessionId: sessionId == const $CopyWithPlaceholder()
          ? _value.sessionId
          // ignore: cast_nullable_to_non_nullable
          : sessionId as String?,
      accessToken: accessToken == const $CopyWithPlaceholder()
          ? _value.accessToken
          // ignore: cast_nullable_to_non_nullable
          : accessToken as String?,
      refreshToken: refreshToken == const $CopyWithPlaceholder()
          ? _value.refreshToken
          // ignore: cast_nullable_to_non_nullable
          : refreshToken as String?,
      tokenType: tokenType == const $CopyWithPlaceholder()
          ? _value.tokenType
          // ignore: cast_nullable_to_non_nullable
          : tokenType as String?,
      expiresIn: expiresIn == const $CopyWithPlaceholder()
          ? _value.expiresIn
          // ignore: cast_nullable_to_non_nullable
          : expiresIn as int?,
      expiresAt: expiresAt == const $CopyWithPlaceholder()
          ? _value.expiresAt
          // ignore: cast_nullable_to_non_nullable
          : expiresAt as DateTime?,
      accountId: accountId == const $CopyWithPlaceholder()
          ? _value.accountId
          // ignore: cast_nullable_to_non_nullable
          : accountId as String?,
      accountSlug: accountSlug == const $CopyWithPlaceholder()
          ? _value.accountSlug
          // ignore: cast_nullable_to_non_nullable
          : accountSlug as String?,
      userId: userId == const $CopyWithPlaceholder()
          ? _value.userId
          // ignore: cast_nullable_to_non_nullable
          : userId as String?,
      email: email == const $CopyWithPlaceholder()
          ? _value.email
          // ignore: cast_nullable_to_non_nullable
          : email as String?,
      displayName: displayName == const $CopyWithPlaceholder()
          ? _value.displayName
          // ignore: cast_nullable_to_non_nullable
          : displayName as String?,
    );
  }
}

extension $SessionCopyWith on Session {
  /// Returns a callable class that can be used as follows: `instanceOfSession.copyWith(...)` or like so:`instanceOfSession.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$SessionCWProxy get copyWith => _$SessionCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

Session _$SessionFromJson(Map<String, dynamic> json) => $checkedCreate(
  'Session',
  json,
  ($checkedConvert) {
    final val = Session(
      sessionId: $checkedConvert('session_id', (v) => v as String?),
      accessToken: $checkedConvert('access_token', (v) => v as String?),
      refreshToken: $checkedConvert('refresh_token', (v) => v as String?),
      tokenType: $checkedConvert('token_type', (v) => v as String?),
      expiresIn: $checkedConvert('expires_in', (v) => (v as num?)?.toInt()),
      expiresAt: $checkedConvert(
        'expires_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      accountId: $checkedConvert('account_id', (v) => v as String?),
      accountSlug: $checkedConvert('account_slug', (v) => v as String?),
      userId: $checkedConvert('user_id', (v) => v as String?),
      email: $checkedConvert('email', (v) => v as String?),
      displayName: $checkedConvert('display_name', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'sessionId': 'session_id',
    'accessToken': 'access_token',
    'refreshToken': 'refresh_token',
    'tokenType': 'token_type',
    'expiresIn': 'expires_in',
    'expiresAt': 'expires_at',
    'accountId': 'account_id',
    'accountSlug': 'account_slug',
    'userId': 'user_id',
    'displayName': 'display_name',
  },
);

Map<String, dynamic> _$SessionToJson(Session instance) => <String, dynamic>{
  'session_id': ?instance.sessionId,
  'access_token': ?instance.accessToken,
  'refresh_token': ?instance.refreshToken,
  'token_type': ?instance.tokenType,
  'expires_in': ?instance.expiresIn,
  'expires_at': ?instance.expiresAt?.toIso8601String(),
  'account_id': ?instance.accountId,
  'account_slug': ?instance.accountSlug,
  'user_id': ?instance.userId,
  'email': ?instance.email,
  'display_name': ?instance.displayName,
};

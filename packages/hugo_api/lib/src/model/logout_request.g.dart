// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'logout_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$LogoutRequestCWProxy {
  LogoutRequest refreshToken(String? refreshToken);

  LogoutRequest sessionId(String? sessionId);

  LogoutRequest allSessions(bool? allSessions);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `LogoutRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// LogoutRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  LogoutRequest call({
    String? refreshToken,
    String? sessionId,
    bool? allSessions,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfLogoutRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfLogoutRequest.copyWith.fieldName(...)`
class _$LogoutRequestCWProxyImpl implements _$LogoutRequestCWProxy {
  const _$LogoutRequestCWProxyImpl(this._value);

  final LogoutRequest _value;

  @override
  LogoutRequest refreshToken(String? refreshToken) =>
      this(refreshToken: refreshToken);

  @override
  LogoutRequest sessionId(String? sessionId) => this(sessionId: sessionId);

  @override
  LogoutRequest allSessions(bool? allSessions) =>
      this(allSessions: allSessions);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `LogoutRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// LogoutRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  LogoutRequest call({
    Object? refreshToken = const $CopyWithPlaceholder(),
    Object? sessionId = const $CopyWithPlaceholder(),
    Object? allSessions = const $CopyWithPlaceholder(),
  }) {
    return LogoutRequest(
      refreshToken: refreshToken == const $CopyWithPlaceholder()
          ? _value.refreshToken
          // ignore: cast_nullable_to_non_nullable
          : refreshToken as String?,
      sessionId: sessionId == const $CopyWithPlaceholder()
          ? _value.sessionId
          // ignore: cast_nullable_to_non_nullable
          : sessionId as String?,
      allSessions: allSessions == const $CopyWithPlaceholder()
          ? _value.allSessions
          // ignore: cast_nullable_to_non_nullable
          : allSessions as bool?,
    );
  }
}

extension $LogoutRequestCopyWith on LogoutRequest {
  /// Returns a callable class that can be used as follows: `instanceOfLogoutRequest.copyWith(...)` or like so:`instanceOfLogoutRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$LogoutRequestCWProxy get copyWith => _$LogoutRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

LogoutRequest _$LogoutRequestFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'LogoutRequest',
      json,
      ($checkedConvert) {
        final val = LogoutRequest(
          refreshToken: $checkedConvert('refresh_token', (v) => v as String?),
          sessionId: $checkedConvert('session_id', (v) => v as String?),
          allSessions: $checkedConvert('all_sessions', (v) => v as bool?),
        );
        return val;
      },
      fieldKeyMap: const {
        'refreshToken': 'refresh_token',
        'sessionId': 'session_id',
        'allSessions': 'all_sessions',
      },
    );

Map<String, dynamic> _$LogoutRequestToJson(LogoutRequest instance) =>
    <String, dynamic>{
      'refresh_token': ?instance.refreshToken,
      'session_id': ?instance.sessionId,
      'all_sessions': ?instance.allSessions,
    };

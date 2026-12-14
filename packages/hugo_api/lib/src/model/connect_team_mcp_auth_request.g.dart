// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'connect_team_mcp_auth_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ConnectTeamMcpAuthRequestCWProxy {
  ConnectTeamMcpAuthRequest credential(String credential);

  ConnectTeamMcpAuthRequest accountHint(String? accountHint);

  ConnectTeamMcpAuthRequest scopes(List<String>? scopes);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ConnectTeamMcpAuthRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ConnectTeamMcpAuthRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  ConnectTeamMcpAuthRequest call({
    String credential,
    String? accountHint,
    List<String>? scopes,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfConnectTeamMcpAuthRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfConnectTeamMcpAuthRequest.copyWith.fieldName(...)`
class _$ConnectTeamMcpAuthRequestCWProxyImpl
    implements _$ConnectTeamMcpAuthRequestCWProxy {
  const _$ConnectTeamMcpAuthRequestCWProxyImpl(this._value);

  final ConnectTeamMcpAuthRequest _value;

  @override
  ConnectTeamMcpAuthRequest credential(String credential) =>
      this(credential: credential);

  @override
  ConnectTeamMcpAuthRequest accountHint(String? accountHint) =>
      this(accountHint: accountHint);

  @override
  ConnectTeamMcpAuthRequest scopes(List<String>? scopes) =>
      this(scopes: scopes);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ConnectTeamMcpAuthRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ConnectTeamMcpAuthRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  ConnectTeamMcpAuthRequest call({
    Object? credential = const $CopyWithPlaceholder(),
    Object? accountHint = const $CopyWithPlaceholder(),
    Object? scopes = const $CopyWithPlaceholder(),
  }) {
    return ConnectTeamMcpAuthRequest(
      credential: credential == const $CopyWithPlaceholder()
          ? _value.credential
          // ignore: cast_nullable_to_non_nullable
          : credential as String,
      accountHint: accountHint == const $CopyWithPlaceholder()
          ? _value.accountHint
          // ignore: cast_nullable_to_non_nullable
          : accountHint as String?,
      scopes: scopes == const $CopyWithPlaceholder()
          ? _value.scopes
          // ignore: cast_nullable_to_non_nullable
          : scopes as List<String>?,
    );
  }
}

extension $ConnectTeamMcpAuthRequestCopyWith on ConnectTeamMcpAuthRequest {
  /// Returns a callable class that can be used as follows: `instanceOfConnectTeamMcpAuthRequest.copyWith(...)` or like so:`instanceOfConnectTeamMcpAuthRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ConnectTeamMcpAuthRequestCWProxy get copyWith =>
      _$ConnectTeamMcpAuthRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ConnectTeamMcpAuthRequest _$ConnectTeamMcpAuthRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'ConnectTeamMcpAuthRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['credential']);
    final val = ConnectTeamMcpAuthRequest(
      credential: $checkedConvert('credential', (v) => v as String),
      accountHint: $checkedConvert('account_hint', (v) => v as String?),
      scopes: $checkedConvert(
        'scopes',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {'accountHint': 'account_hint'},
);

Map<String, dynamic> _$ConnectTeamMcpAuthRequestToJson(
  ConnectTeamMcpAuthRequest instance,
) => <String, dynamic>{
  'credential': instance.credential,
  'account_hint': ?instance.accountHint,
  'scopes': ?instance.scopes,
};

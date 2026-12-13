// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'create_credential_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$CreateCredentialRequestCWProxy {
  CreateCredentialRequest name(String name);

  CreateCredentialRequest scope(CredentialScope? scope);

  CreateCredentialRequest kind(CredentialKind kind);

  CreateCredentialRequest sitePatterns(List<String>? sitePatterns);

  CreateCredentialRequest usernameHint(String? usernameHint);

  CreateCredentialRequest allowedTools(List<String>? allowedTools);

  CreateCredentialRequest allowedBotIds(List<String>? allowedBotIds);

  CreateCredentialRequest payload(Map<String, String> payload);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CreateCredentialRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CreateCredentialRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CreateCredentialRequest call({
    String name,
    CredentialScope? scope,
    CredentialKind kind,
    List<String>? sitePatterns,
    String? usernameHint,
    List<String>? allowedTools,
    List<String>? allowedBotIds,
    Map<String, String> payload,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfCreateCredentialRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfCreateCredentialRequest.copyWith.fieldName(...)`
class _$CreateCredentialRequestCWProxyImpl
    implements _$CreateCredentialRequestCWProxy {
  const _$CreateCredentialRequestCWProxyImpl(this._value);

  final CreateCredentialRequest _value;

  @override
  CreateCredentialRequest name(String name) => this(name: name);

  @override
  CreateCredentialRequest scope(CredentialScope? scope) => this(scope: scope);

  @override
  CreateCredentialRequest kind(CredentialKind kind) => this(kind: kind);

  @override
  CreateCredentialRequest sitePatterns(List<String>? sitePatterns) =>
      this(sitePatterns: sitePatterns);

  @override
  CreateCredentialRequest usernameHint(String? usernameHint) =>
      this(usernameHint: usernameHint);

  @override
  CreateCredentialRequest allowedTools(List<String>? allowedTools) =>
      this(allowedTools: allowedTools);

  @override
  CreateCredentialRequest allowedBotIds(List<String>? allowedBotIds) =>
      this(allowedBotIds: allowedBotIds);

  @override
  CreateCredentialRequest payload(Map<String, String> payload) =>
      this(payload: payload);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CreateCredentialRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CreateCredentialRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CreateCredentialRequest call({
    Object? name = const $CopyWithPlaceholder(),
    Object? scope = const $CopyWithPlaceholder(),
    Object? kind = const $CopyWithPlaceholder(),
    Object? sitePatterns = const $CopyWithPlaceholder(),
    Object? usernameHint = const $CopyWithPlaceholder(),
    Object? allowedTools = const $CopyWithPlaceholder(),
    Object? allowedBotIds = const $CopyWithPlaceholder(),
    Object? payload = const $CopyWithPlaceholder(),
  }) {
    return CreateCredentialRequest(
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String,
      scope: scope == const $CopyWithPlaceholder()
          ? _value.scope
          // ignore: cast_nullable_to_non_nullable
          : scope as CredentialScope?,
      kind: kind == const $CopyWithPlaceholder()
          ? _value.kind
          // ignore: cast_nullable_to_non_nullable
          : kind as CredentialKind,
      sitePatterns: sitePatterns == const $CopyWithPlaceholder()
          ? _value.sitePatterns
          // ignore: cast_nullable_to_non_nullable
          : sitePatterns as List<String>?,
      usernameHint: usernameHint == const $CopyWithPlaceholder()
          ? _value.usernameHint
          // ignore: cast_nullable_to_non_nullable
          : usernameHint as String?,
      allowedTools: allowedTools == const $CopyWithPlaceholder()
          ? _value.allowedTools
          // ignore: cast_nullable_to_non_nullable
          : allowedTools as List<String>?,
      allowedBotIds: allowedBotIds == const $CopyWithPlaceholder()
          ? _value.allowedBotIds
          // ignore: cast_nullable_to_non_nullable
          : allowedBotIds as List<String>?,
      payload: payload == const $CopyWithPlaceholder()
          ? _value.payload
          // ignore: cast_nullable_to_non_nullable
          : payload as Map<String, String>,
    );
  }
}

extension $CreateCredentialRequestCopyWith on CreateCredentialRequest {
  /// Returns a callable class that can be used as follows: `instanceOfCreateCredentialRequest.copyWith(...)` or like so:`instanceOfCreateCredentialRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$CreateCredentialRequestCWProxy get copyWith =>
      _$CreateCredentialRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

CreateCredentialRequest _$CreateCredentialRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'CreateCredentialRequest',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['name', 'kind', 'payload']);
    final val = CreateCredentialRequest(
      name: $checkedConvert('name', (v) => v as String),
      scope: $checkedConvert(
        'scope',
        (v) => $enumDecodeNullable(_$CredentialScopeEnumMap, v),
      ),
      kind: $checkedConvert(
        'kind',
        (v) => $enumDecode(_$CredentialKindEnumMap, v),
      ),
      sitePatterns: $checkedConvert(
        'site_patterns',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      usernameHint: $checkedConvert('username_hint', (v) => v as String?),
      allowedTools: $checkedConvert(
        'allowed_tools',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      allowedBotIds: $checkedConvert(
        'allowed_bot_ids',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      payload: $checkedConvert(
        'payload',
        (v) => Map<String, String>.from(v as Map),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'sitePatterns': 'site_patterns',
    'usernameHint': 'username_hint',
    'allowedTools': 'allowed_tools',
    'allowedBotIds': 'allowed_bot_ids',
  },
);

Map<String, dynamic> _$CreateCredentialRequestToJson(
  CreateCredentialRequest instance,
) => <String, dynamic>{
  'name': instance.name,
  'scope': ?_$CredentialScopeEnumMap[instance.scope],
  'kind': _$CredentialKindEnumMap[instance.kind]!,
  'site_patterns': ?instance.sitePatterns,
  'username_hint': ?instance.usernameHint,
  'allowed_tools': ?instance.allowedTools,
  'allowed_bot_ids': ?instance.allowedBotIds,
  'payload': instance.payload,
};

const _$CredentialScopeEnumMap = {
  CredentialScope.user: 'user',
  CredentialScope.bot: 'bot',
  CredentialScope.account: 'account',
};

const _$CredentialKindEnumMap = {
  CredentialKind.login: 'login',
  CredentialKind.password: 'password',
  CredentialKind.apiToken: 'api_token',
  CredentialKind.totpSeed: 'totp_seed',
  CredentialKind.headerBundle: 'header_bundle',
};

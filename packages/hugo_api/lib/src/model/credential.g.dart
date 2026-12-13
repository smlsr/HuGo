// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'credential.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$CredentialCWProxy {
  Credential id(String id);

  Credential scope(CredentialScope scope);

  Credential ownerUserId(String? ownerUserId);

  Credential name(String name);

  Credential kind(CredentialKind kind);

  Credential sitePatterns(List<String> sitePatterns);

  Credential usernameHint(String? usernameHint);

  Credential keyVersion(String keyVersion);

  Credential allowedTools(List<String> allowedTools);

  Credential allowedBotIds(List<String> allowedBotIds);

  Credential createdBy(String createdBy);

  Credential rotatedAt(DateTime? rotatedAt);

  Credential lastUsedAt(DateTime? lastUsedAt);

  Credential revokedAt(DateTime? revokedAt);

  Credential version(int version);

  Credential createdAt(DateTime createdAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Credential(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Credential(...).copyWith(id: 12, name: "My name")
  /// ````
  Credential call({
    String id,
    CredentialScope scope,
    String? ownerUserId,
    String name,
    CredentialKind kind,
    List<String> sitePatterns,
    String? usernameHint,
    String keyVersion,
    List<String> allowedTools,
    List<String> allowedBotIds,
    String createdBy,
    DateTime? rotatedAt,
    DateTime? lastUsedAt,
    DateTime? revokedAt,
    int version,
    DateTime createdAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfCredential.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfCredential.copyWith.fieldName(...)`
class _$CredentialCWProxyImpl implements _$CredentialCWProxy {
  const _$CredentialCWProxyImpl(this._value);

  final Credential _value;

  @override
  Credential id(String id) => this(id: id);

  @override
  Credential scope(CredentialScope scope) => this(scope: scope);

  @override
  Credential ownerUserId(String? ownerUserId) => this(ownerUserId: ownerUserId);

  @override
  Credential name(String name) => this(name: name);

  @override
  Credential kind(CredentialKind kind) => this(kind: kind);

  @override
  Credential sitePatterns(List<String> sitePatterns) =>
      this(sitePatterns: sitePatterns);

  @override
  Credential usernameHint(String? usernameHint) =>
      this(usernameHint: usernameHint);

  @override
  Credential keyVersion(String keyVersion) => this(keyVersion: keyVersion);

  @override
  Credential allowedTools(List<String> allowedTools) =>
      this(allowedTools: allowedTools);

  @override
  Credential allowedBotIds(List<String> allowedBotIds) =>
      this(allowedBotIds: allowedBotIds);

  @override
  Credential createdBy(String createdBy) => this(createdBy: createdBy);

  @override
  Credential rotatedAt(DateTime? rotatedAt) => this(rotatedAt: rotatedAt);

  @override
  Credential lastUsedAt(DateTime? lastUsedAt) => this(lastUsedAt: lastUsedAt);

  @override
  Credential revokedAt(DateTime? revokedAt) => this(revokedAt: revokedAt);

  @override
  Credential version(int version) => this(version: version);

  @override
  Credential createdAt(DateTime createdAt) => this(createdAt: createdAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `Credential(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// Credential(...).copyWith(id: 12, name: "My name")
  /// ````
  Credential call({
    Object? id = const $CopyWithPlaceholder(),
    Object? scope = const $CopyWithPlaceholder(),
    Object? ownerUserId = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
    Object? kind = const $CopyWithPlaceholder(),
    Object? sitePatterns = const $CopyWithPlaceholder(),
    Object? usernameHint = const $CopyWithPlaceholder(),
    Object? keyVersion = const $CopyWithPlaceholder(),
    Object? allowedTools = const $CopyWithPlaceholder(),
    Object? allowedBotIds = const $CopyWithPlaceholder(),
    Object? createdBy = const $CopyWithPlaceholder(),
    Object? rotatedAt = const $CopyWithPlaceholder(),
    Object? lastUsedAt = const $CopyWithPlaceholder(),
    Object? revokedAt = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
    Object? createdAt = const $CopyWithPlaceholder(),
  }) {
    return Credential(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      scope: scope == const $CopyWithPlaceholder()
          ? _value.scope
          // ignore: cast_nullable_to_non_nullable
          : scope as CredentialScope,
      ownerUserId: ownerUserId == const $CopyWithPlaceholder()
          ? _value.ownerUserId
          // ignore: cast_nullable_to_non_nullable
          : ownerUserId as String?,
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String,
      kind: kind == const $CopyWithPlaceholder()
          ? _value.kind
          // ignore: cast_nullable_to_non_nullable
          : kind as CredentialKind,
      sitePatterns: sitePatterns == const $CopyWithPlaceholder()
          ? _value.sitePatterns
          // ignore: cast_nullable_to_non_nullable
          : sitePatterns as List<String>,
      usernameHint: usernameHint == const $CopyWithPlaceholder()
          ? _value.usernameHint
          // ignore: cast_nullable_to_non_nullable
          : usernameHint as String?,
      keyVersion: keyVersion == const $CopyWithPlaceholder()
          ? _value.keyVersion
          // ignore: cast_nullable_to_non_nullable
          : keyVersion as String,
      allowedTools: allowedTools == const $CopyWithPlaceholder()
          ? _value.allowedTools
          // ignore: cast_nullable_to_non_nullable
          : allowedTools as List<String>,
      allowedBotIds: allowedBotIds == const $CopyWithPlaceholder()
          ? _value.allowedBotIds
          // ignore: cast_nullable_to_non_nullable
          : allowedBotIds as List<String>,
      createdBy: createdBy == const $CopyWithPlaceholder()
          ? _value.createdBy
          // ignore: cast_nullable_to_non_nullable
          : createdBy as String,
      rotatedAt: rotatedAt == const $CopyWithPlaceholder()
          ? _value.rotatedAt
          // ignore: cast_nullable_to_non_nullable
          : rotatedAt as DateTime?,
      lastUsedAt: lastUsedAt == const $CopyWithPlaceholder()
          ? _value.lastUsedAt
          // ignore: cast_nullable_to_non_nullable
          : lastUsedAt as DateTime?,
      revokedAt: revokedAt == const $CopyWithPlaceholder()
          ? _value.revokedAt
          // ignore: cast_nullable_to_non_nullable
          : revokedAt as DateTime?,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as int,
      createdAt: createdAt == const $CopyWithPlaceholder()
          ? _value.createdAt
          // ignore: cast_nullable_to_non_nullable
          : createdAt as DateTime,
    );
  }
}

extension $CredentialCopyWith on Credential {
  /// Returns a callable class that can be used as follows: `instanceOfCredential.copyWith(...)` or like so:`instanceOfCredential.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$CredentialCWProxy get copyWith => _$CredentialCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

Credential _$CredentialFromJson(Map<String, dynamic> json) => $checkedCreate(
  'Credential',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'id',
        'scope',
        'name',
        'kind',
        'site_patterns',
        'key_version',
        'allowed_tools',
        'allowed_bot_ids',
        'created_by',
        'version',
        'created_at',
      ],
    );
    final val = Credential(
      id: $checkedConvert('id', (v) => v as String),
      scope: $checkedConvert(
        'scope',
        (v) => $enumDecode(_$CredentialScopeEnumMap, v),
      ),
      ownerUserId: $checkedConvert('owner_user_id', (v) => v as String?),
      name: $checkedConvert('name', (v) => v as String),
      kind: $checkedConvert(
        'kind',
        (v) => $enumDecode(_$CredentialKindEnumMap, v),
      ),
      sitePatterns: $checkedConvert(
        'site_patterns',
        (v) => (v as List<dynamic>).map((e) => e as String).toList(),
      ),
      usernameHint: $checkedConvert('username_hint', (v) => v as String?),
      keyVersion: $checkedConvert('key_version', (v) => v as String),
      allowedTools: $checkedConvert(
        'allowed_tools',
        (v) => (v as List<dynamic>).map((e) => e as String).toList(),
      ),
      allowedBotIds: $checkedConvert(
        'allowed_bot_ids',
        (v) => (v as List<dynamic>).map((e) => e as String).toList(),
      ),
      createdBy: $checkedConvert('created_by', (v) => v as String),
      rotatedAt: $checkedConvert(
        'rotated_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      lastUsedAt: $checkedConvert(
        'last_used_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      revokedAt: $checkedConvert(
        'revoked_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      version: $checkedConvert('version', (v) => (v as num).toInt()),
      createdAt: $checkedConvert(
        'created_at',
        (v) => DateTime.parse(v as String),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'ownerUserId': 'owner_user_id',
    'sitePatterns': 'site_patterns',
    'usernameHint': 'username_hint',
    'keyVersion': 'key_version',
    'allowedTools': 'allowed_tools',
    'allowedBotIds': 'allowed_bot_ids',
    'createdBy': 'created_by',
    'rotatedAt': 'rotated_at',
    'lastUsedAt': 'last_used_at',
    'revokedAt': 'revoked_at',
    'createdAt': 'created_at',
  },
);

Map<String, dynamic> _$CredentialToJson(Credential instance) =>
    <String, dynamic>{
      'id': instance.id,
      'scope': _$CredentialScopeEnumMap[instance.scope]!,
      'owner_user_id': ?instance.ownerUserId,
      'name': instance.name,
      'kind': _$CredentialKindEnumMap[instance.kind]!,
      'site_patterns': instance.sitePatterns,
      'username_hint': ?instance.usernameHint,
      'key_version': instance.keyVersion,
      'allowed_tools': instance.allowedTools,
      'allowed_bot_ids': instance.allowedBotIds,
      'created_by': instance.createdBy,
      'rotated_at': ?instance.rotatedAt?.toIso8601String(),
      'last_used_at': ?instance.lastUsedAt?.toIso8601String(),
      'revoked_at': ?instance.revokedAt?.toIso8601String(),
      'version': instance.version,
      'created_at': instance.createdAt.toIso8601String(),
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

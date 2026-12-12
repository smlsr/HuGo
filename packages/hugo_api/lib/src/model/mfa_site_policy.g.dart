// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'mfa_site_policy.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$MFASitePolicyCWProxy {
  MFASitePolicy id(String id);

  MFASitePolicy botId(String? botId);

  MFASitePolicy domain(String domain);

  MFASitePolicy preferLocalHostProfile(bool preferLocalHostProfile);

  MFASitePolicy vaultTotpSecretId(String? vaultTotpSecretId);

  MFASitePolicy hasVaultTotp(bool hasVaultTotp);

  MFASitePolicy allowMailOtpMatch(bool allowMailOtpMatch);

  MFASitePolicy allowSmsOtpMatch(bool allowSmsOtpMatch);

  MFASitePolicy otpSenderAllowlist(List<String> otpSenderAllowlist);

  MFASitePolicy otpWindowSec(int otpWindowSec);

  MFASitePolicy maxAttempts(int maxAttempts);

  MFASitePolicy updatedAt(DateTime updatedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `MFASitePolicy(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// MFASitePolicy(...).copyWith(id: 12, name: "My name")
  /// ````
  MFASitePolicy call({
    String id,
    String? botId,
    String domain,
    bool preferLocalHostProfile,
    String? vaultTotpSecretId,
    bool hasVaultTotp,
    bool allowMailOtpMatch,
    bool allowSmsOtpMatch,
    List<String> otpSenderAllowlist,
    int otpWindowSec,
    int maxAttempts,
    DateTime updatedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfMFASitePolicy.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfMFASitePolicy.copyWith.fieldName(...)`
class _$MFASitePolicyCWProxyImpl implements _$MFASitePolicyCWProxy {
  const _$MFASitePolicyCWProxyImpl(this._value);

  final MFASitePolicy _value;

  @override
  MFASitePolicy id(String id) => this(id: id);

  @override
  MFASitePolicy botId(String? botId) => this(botId: botId);

  @override
  MFASitePolicy domain(String domain) => this(domain: domain);

  @override
  MFASitePolicy preferLocalHostProfile(bool preferLocalHostProfile) =>
      this(preferLocalHostProfile: preferLocalHostProfile);

  @override
  MFASitePolicy vaultTotpSecretId(String? vaultTotpSecretId) =>
      this(vaultTotpSecretId: vaultTotpSecretId);

  @override
  MFASitePolicy hasVaultTotp(bool hasVaultTotp) =>
      this(hasVaultTotp: hasVaultTotp);

  @override
  MFASitePolicy allowMailOtpMatch(bool allowMailOtpMatch) =>
      this(allowMailOtpMatch: allowMailOtpMatch);

  @override
  MFASitePolicy allowSmsOtpMatch(bool allowSmsOtpMatch) =>
      this(allowSmsOtpMatch: allowSmsOtpMatch);

  @override
  MFASitePolicy otpSenderAllowlist(List<String> otpSenderAllowlist) =>
      this(otpSenderAllowlist: otpSenderAllowlist);

  @override
  MFASitePolicy otpWindowSec(int otpWindowSec) =>
      this(otpWindowSec: otpWindowSec);

  @override
  MFASitePolicy maxAttempts(int maxAttempts) => this(maxAttempts: maxAttempts);

  @override
  MFASitePolicy updatedAt(DateTime updatedAt) => this(updatedAt: updatedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `MFASitePolicy(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// MFASitePolicy(...).copyWith(id: 12, name: "My name")
  /// ````
  MFASitePolicy call({
    Object? id = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? domain = const $CopyWithPlaceholder(),
    Object? preferLocalHostProfile = const $CopyWithPlaceholder(),
    Object? vaultTotpSecretId = const $CopyWithPlaceholder(),
    Object? hasVaultTotp = const $CopyWithPlaceholder(),
    Object? allowMailOtpMatch = const $CopyWithPlaceholder(),
    Object? allowSmsOtpMatch = const $CopyWithPlaceholder(),
    Object? otpSenderAllowlist = const $CopyWithPlaceholder(),
    Object? otpWindowSec = const $CopyWithPlaceholder(),
    Object? maxAttempts = const $CopyWithPlaceholder(),
    Object? updatedAt = const $CopyWithPlaceholder(),
  }) {
    return MFASitePolicy(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
      domain: domain == const $CopyWithPlaceholder()
          ? _value.domain
          // ignore: cast_nullable_to_non_nullable
          : domain as String,
      preferLocalHostProfile:
          preferLocalHostProfile == const $CopyWithPlaceholder()
          ? _value.preferLocalHostProfile
          // ignore: cast_nullable_to_non_nullable
          : preferLocalHostProfile as bool,
      vaultTotpSecretId: vaultTotpSecretId == const $CopyWithPlaceholder()
          ? _value.vaultTotpSecretId
          // ignore: cast_nullable_to_non_nullable
          : vaultTotpSecretId as String?,
      hasVaultTotp: hasVaultTotp == const $CopyWithPlaceholder()
          ? _value.hasVaultTotp
          // ignore: cast_nullable_to_non_nullable
          : hasVaultTotp as bool,
      allowMailOtpMatch: allowMailOtpMatch == const $CopyWithPlaceholder()
          ? _value.allowMailOtpMatch
          // ignore: cast_nullable_to_non_nullable
          : allowMailOtpMatch as bool,
      allowSmsOtpMatch: allowSmsOtpMatch == const $CopyWithPlaceholder()
          ? _value.allowSmsOtpMatch
          // ignore: cast_nullable_to_non_nullable
          : allowSmsOtpMatch as bool,
      otpSenderAllowlist: otpSenderAllowlist == const $CopyWithPlaceholder()
          ? _value.otpSenderAllowlist
          // ignore: cast_nullable_to_non_nullable
          : otpSenderAllowlist as List<String>,
      otpWindowSec: otpWindowSec == const $CopyWithPlaceholder()
          ? _value.otpWindowSec
          // ignore: cast_nullable_to_non_nullable
          : otpWindowSec as int,
      maxAttempts: maxAttempts == const $CopyWithPlaceholder()
          ? _value.maxAttempts
          // ignore: cast_nullable_to_non_nullable
          : maxAttempts as int,
      updatedAt: updatedAt == const $CopyWithPlaceholder()
          ? _value.updatedAt
          // ignore: cast_nullable_to_non_nullable
          : updatedAt as DateTime,
    );
  }
}

extension $MFASitePolicyCopyWith on MFASitePolicy {
  /// Returns a callable class that can be used as follows: `instanceOfMFASitePolicy.copyWith(...)` or like so:`instanceOfMFASitePolicy.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$MFASitePolicyCWProxy get copyWith => _$MFASitePolicyCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

MFASitePolicy _$MFASitePolicyFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'MFASitePolicy',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'id',
            'domain',
            'prefer_local_host_profile',
            'has_vault_totp',
            'allow_mail_otp_match',
            'allow_sms_otp_match',
            'otp_sender_allowlist',
            'otp_window_sec',
            'max_attempts',
            'updated_at',
          ],
        );
        final val = MFASitePolicy(
          id: $checkedConvert('id', (v) => v as String),
          botId: $checkedConvert('bot_id', (v) => v as String?),
          domain: $checkedConvert('domain', (v) => v as String),
          preferLocalHostProfile: $checkedConvert(
            'prefer_local_host_profile',
            (v) => v as bool,
          ),
          vaultTotpSecretId: $checkedConvert(
            'vault_totp_secret_id',
            (v) => v as String?,
          ),
          hasVaultTotp: $checkedConvert('has_vault_totp', (v) => v as bool),
          allowMailOtpMatch: $checkedConvert(
            'allow_mail_otp_match',
            (v) => v as bool,
          ),
          allowSmsOtpMatch: $checkedConvert(
            'allow_sms_otp_match',
            (v) => v as bool,
          ),
          otpSenderAllowlist: $checkedConvert(
            'otp_sender_allowlist',
            (v) => (v as List<dynamic>).map((e) => e as String).toList(),
          ),
          otpWindowSec: $checkedConvert(
            'otp_window_sec',
            (v) => (v as num).toInt(),
          ),
          maxAttempts: $checkedConvert(
            'max_attempts',
            (v) => (v as num).toInt(),
          ),
          updatedAt: $checkedConvert(
            'updated_at',
            (v) => DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'botId': 'bot_id',
        'preferLocalHostProfile': 'prefer_local_host_profile',
        'vaultTotpSecretId': 'vault_totp_secret_id',
        'hasVaultTotp': 'has_vault_totp',
        'allowMailOtpMatch': 'allow_mail_otp_match',
        'allowSmsOtpMatch': 'allow_sms_otp_match',
        'otpSenderAllowlist': 'otp_sender_allowlist',
        'otpWindowSec': 'otp_window_sec',
        'maxAttempts': 'max_attempts',
        'updatedAt': 'updated_at',
      },
    );

Map<String, dynamic> _$MFASitePolicyToJson(MFASitePolicy instance) =>
    <String, dynamic>{
      'id': instance.id,
      'bot_id': ?instance.botId,
      'domain': instance.domain,
      'prefer_local_host_profile': instance.preferLocalHostProfile,
      'vault_totp_secret_id': ?instance.vaultTotpSecretId,
      'has_vault_totp': instance.hasVaultTotp,
      'allow_mail_otp_match': instance.allowMailOtpMatch,
      'allow_sms_otp_match': instance.allowSmsOtpMatch,
      'otp_sender_allowlist': instance.otpSenderAllowlist,
      'otp_window_sec': instance.otpWindowSec,
      'max_attempts': instance.maxAttempts,
      'updated_at': instance.updatedAt.toIso8601String(),
    };

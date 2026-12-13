// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'mfa_site_policy_input.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$MFASitePolicyInputCWProxy {
  MFASitePolicyInput id(String? id);

  MFASitePolicyInput botId(String? botId);

  MFASitePolicyInput domain(String domain);

  MFASitePolicyInput preferLocalHostProfile(bool? preferLocalHostProfile);

  MFASitePolicyInput vaultTotpSecretId(String? vaultTotpSecretId);

  MFASitePolicyInput allowMailOtpMatch(bool? allowMailOtpMatch);

  MFASitePolicyInput allowSmsOtpMatch(bool? allowSmsOtpMatch);

  MFASitePolicyInput otpSenderAllowlist(List<String>? otpSenderAllowlist);

  MFASitePolicyInput otpWindowSec(int? otpWindowSec);

  MFASitePolicyInput maxAttempts(int? maxAttempts);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `MFASitePolicyInput(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// MFASitePolicyInput(...).copyWith(id: 12, name: "My name")
  /// ````
  MFASitePolicyInput call({
    String? id,
    String? botId,
    String domain,
    bool? preferLocalHostProfile,
    String? vaultTotpSecretId,
    bool? allowMailOtpMatch,
    bool? allowSmsOtpMatch,
    List<String>? otpSenderAllowlist,
    int? otpWindowSec,
    int? maxAttempts,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfMFASitePolicyInput.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfMFASitePolicyInput.copyWith.fieldName(...)`
class _$MFASitePolicyInputCWProxyImpl implements _$MFASitePolicyInputCWProxy {
  const _$MFASitePolicyInputCWProxyImpl(this._value);

  final MFASitePolicyInput _value;

  @override
  MFASitePolicyInput id(String? id) => this(id: id);

  @override
  MFASitePolicyInput botId(String? botId) => this(botId: botId);

  @override
  MFASitePolicyInput domain(String domain) => this(domain: domain);

  @override
  MFASitePolicyInput preferLocalHostProfile(bool? preferLocalHostProfile) =>
      this(preferLocalHostProfile: preferLocalHostProfile);

  @override
  MFASitePolicyInput vaultTotpSecretId(String? vaultTotpSecretId) =>
      this(vaultTotpSecretId: vaultTotpSecretId);

  @override
  MFASitePolicyInput allowMailOtpMatch(bool? allowMailOtpMatch) =>
      this(allowMailOtpMatch: allowMailOtpMatch);

  @override
  MFASitePolicyInput allowSmsOtpMatch(bool? allowSmsOtpMatch) =>
      this(allowSmsOtpMatch: allowSmsOtpMatch);

  @override
  MFASitePolicyInput otpSenderAllowlist(List<String>? otpSenderAllowlist) =>
      this(otpSenderAllowlist: otpSenderAllowlist);

  @override
  MFASitePolicyInput otpWindowSec(int? otpWindowSec) =>
      this(otpWindowSec: otpWindowSec);

  @override
  MFASitePolicyInput maxAttempts(int? maxAttempts) =>
      this(maxAttempts: maxAttempts);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `MFASitePolicyInput(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// MFASitePolicyInput(...).copyWith(id: 12, name: "My name")
  /// ````
  MFASitePolicyInput call({
    Object? id = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? domain = const $CopyWithPlaceholder(),
    Object? preferLocalHostProfile = const $CopyWithPlaceholder(),
    Object? vaultTotpSecretId = const $CopyWithPlaceholder(),
    Object? allowMailOtpMatch = const $CopyWithPlaceholder(),
    Object? allowSmsOtpMatch = const $CopyWithPlaceholder(),
    Object? otpSenderAllowlist = const $CopyWithPlaceholder(),
    Object? otpWindowSec = const $CopyWithPlaceholder(),
    Object? maxAttempts = const $CopyWithPlaceholder(),
  }) {
    return MFASitePolicyInput(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String?,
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
          : preferLocalHostProfile as bool?,
      vaultTotpSecretId: vaultTotpSecretId == const $CopyWithPlaceholder()
          ? _value.vaultTotpSecretId
          // ignore: cast_nullable_to_non_nullable
          : vaultTotpSecretId as String?,
      allowMailOtpMatch: allowMailOtpMatch == const $CopyWithPlaceholder()
          ? _value.allowMailOtpMatch
          // ignore: cast_nullable_to_non_nullable
          : allowMailOtpMatch as bool?,
      allowSmsOtpMatch: allowSmsOtpMatch == const $CopyWithPlaceholder()
          ? _value.allowSmsOtpMatch
          // ignore: cast_nullable_to_non_nullable
          : allowSmsOtpMatch as bool?,
      otpSenderAllowlist: otpSenderAllowlist == const $CopyWithPlaceholder()
          ? _value.otpSenderAllowlist
          // ignore: cast_nullable_to_non_nullable
          : otpSenderAllowlist as List<String>?,
      otpWindowSec: otpWindowSec == const $CopyWithPlaceholder()
          ? _value.otpWindowSec
          // ignore: cast_nullable_to_non_nullable
          : otpWindowSec as int?,
      maxAttempts: maxAttempts == const $CopyWithPlaceholder()
          ? _value.maxAttempts
          // ignore: cast_nullable_to_non_nullable
          : maxAttempts as int?,
    );
  }
}

extension $MFASitePolicyInputCopyWith on MFASitePolicyInput {
  /// Returns a callable class that can be used as follows: `instanceOfMFASitePolicyInput.copyWith(...)` or like so:`instanceOfMFASitePolicyInput.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$MFASitePolicyInputCWProxy get copyWith =>
      _$MFASitePolicyInputCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

MFASitePolicyInput _$MFASitePolicyInputFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'MFASitePolicyInput',
      json,
      ($checkedConvert) {
        $checkKeys(json, requiredKeys: const ['domain']);
        final val = MFASitePolicyInput(
          id: $checkedConvert('id', (v) => v as String?),
          botId: $checkedConvert('bot_id', (v) => v as String?),
          domain: $checkedConvert('domain', (v) => v as String),
          preferLocalHostProfile: $checkedConvert(
            'prefer_local_host_profile',
            (v) => v as bool?,
          ),
          vaultTotpSecretId: $checkedConvert(
            'vault_totp_secret_id',
            (v) => v as String?,
          ),
          allowMailOtpMatch: $checkedConvert(
            'allow_mail_otp_match',
            (v) => v as bool?,
          ),
          allowSmsOtpMatch: $checkedConvert(
            'allow_sms_otp_match',
            (v) => v as bool?,
          ),
          otpSenderAllowlist: $checkedConvert(
            'otp_sender_allowlist',
            (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
          ),
          otpWindowSec: $checkedConvert(
            'otp_window_sec',
            (v) => (v as num?)?.toInt(),
          ),
          maxAttempts: $checkedConvert(
            'max_attempts',
            (v) => (v as num?)?.toInt(),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'botId': 'bot_id',
        'preferLocalHostProfile': 'prefer_local_host_profile',
        'vaultTotpSecretId': 'vault_totp_secret_id',
        'allowMailOtpMatch': 'allow_mail_otp_match',
        'allowSmsOtpMatch': 'allow_sms_otp_match',
        'otpSenderAllowlist': 'otp_sender_allowlist',
        'otpWindowSec': 'otp_window_sec',
        'maxAttempts': 'max_attempts',
      },
    );

Map<String, dynamic> _$MFASitePolicyInputToJson(MFASitePolicyInput instance) =>
    <String, dynamic>{
      'id': ?instance.id,
      'bot_id': ?instance.botId,
      'domain': instance.domain,
      'prefer_local_host_profile': ?instance.preferLocalHostProfile,
      'vault_totp_secret_id': ?instance.vaultTotpSecretId,
      'allow_mail_otp_match': ?instance.allowMailOtpMatch,
      'allow_sms_otp_match': ?instance.allowSmsOtpMatch,
      'otp_sender_allowlist': ?instance.otpSenderAllowlist,
      'otp_window_sec': ?instance.otpWindowSec,
      'max_attempts': ?instance.maxAttempts,
    };

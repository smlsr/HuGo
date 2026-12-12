//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'mfa_site_policy.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class MFASitePolicy {
  /// Returns a new [MFASitePolicy] instance.
  MFASitePolicy({

    required  this.id,

     this.botId,

    required  this.domain,

    required  this.preferLocalHostProfile,

     this.vaultTotpSecretId,

    required  this.hasVaultTotp,

    required  this.allowMailOtpMatch,

    required  this.allowSmsOtpMatch,

    required  this.otpSenderAllowlist,

    required  this.otpWindowSec,

    required  this.maxAttempts,

    required  this.updatedAt,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



  @JsonKey(
    
    name: r'domain',
    required: true,
    includeIfNull: false,
  )


  final String domain;



  @JsonKey(
    
    name: r'prefer_local_host_profile',
    required: true,
    includeIfNull: false,
  )


  final bool preferLocalHostProfile;



      /// Opaque Login Vault credential reference ID for TOTP generation (never a plaintext seed).
  @JsonKey(
    
    name: r'vault_totp_secret_id',
    required: false,
    includeIfNull: false,
  )


  final String? vaultTotpSecretId;



  @JsonKey(
    
    name: r'has_vault_totp',
    required: true,
    includeIfNull: false,
  )


  final bool hasVaultTotp;



  @JsonKey(
    
    name: r'allow_mail_otp_match',
    required: true,
    includeIfNull: false,
  )


  final bool allowMailOtpMatch;



  @JsonKey(
    
    name: r'allow_sms_otp_match',
    required: true,
    includeIfNull: false,
  )


  final bool allowSmsOtpMatch;



  @JsonKey(
    
    name: r'otp_sender_allowlist',
    required: true,
    includeIfNull: false,
  )


  final List<String> otpSenderAllowlist;



          // minimum: 1
          // maximum: 600
  @JsonKey(
    
    name: r'otp_window_sec',
    required: true,
    includeIfNull: false,
  )


  final int otpWindowSec;



          // minimum: 1
          // maximum: 10
  @JsonKey(
    
    name: r'max_attempts',
    required: true,
    includeIfNull: false,
  )


  final int maxAttempts;



  @JsonKey(
    
    name: r'updated_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime updatedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is MFASitePolicy &&
      other.id == id &&
      other.botId == botId &&
      other.domain == domain &&
      other.preferLocalHostProfile == preferLocalHostProfile &&
      other.vaultTotpSecretId == vaultTotpSecretId &&
      other.hasVaultTotp == hasVaultTotp &&
      other.allowMailOtpMatch == allowMailOtpMatch &&
      other.allowSmsOtpMatch == allowSmsOtpMatch &&
      other.otpSenderAllowlist == otpSenderAllowlist &&
      other.otpWindowSec == otpWindowSec &&
      other.maxAttempts == maxAttempts &&
      other.updatedAt == updatedAt;

    @override
    int get hashCode =>
        id.hashCode +
        botId.hashCode +
        domain.hashCode +
        preferLocalHostProfile.hashCode +
        vaultTotpSecretId.hashCode +
        hasVaultTotp.hashCode +
        allowMailOtpMatch.hashCode +
        allowSmsOtpMatch.hashCode +
        otpSenderAllowlist.hashCode +
        otpWindowSec.hashCode +
        maxAttempts.hashCode +
        updatedAt.hashCode;

  factory MFASitePolicy.fromJson(Map<String, dynamic> json) => _$MFASitePolicyFromJson(json);

  Map<String, dynamic> toJson() => _$MFASitePolicyToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


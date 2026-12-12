//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'mfa_site_policy_input.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class MFASitePolicyInput {
  /// Returns a new [MFASitePolicyInput] instance.
  MFASitePolicyInput({

     this.id,

     this.botId,

    required  this.domain,

     this.preferLocalHostProfile,

     this.vaultTotpSecretId,

     this.allowMailOtpMatch,

     this.allowSmsOtpMatch,

     this.otpSenderAllowlist,

     this.otpWindowSec,

     this.maxAttempts,
  });

  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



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
    required: false,
    includeIfNull: false,
  )


  final bool? preferLocalHostProfile;



  @JsonKey(
    
    name: r'vault_totp_secret_id',
    required: false,
    includeIfNull: false,
  )


  final String? vaultTotpSecretId;



  @JsonKey(
    
    name: r'allow_mail_otp_match',
    required: false,
    includeIfNull: false,
  )


  final bool? allowMailOtpMatch;



  @JsonKey(
    
    name: r'allow_sms_otp_match',
    required: false,
    includeIfNull: false,
  )


  final bool? allowSmsOtpMatch;



  @JsonKey(
    
    name: r'otp_sender_allowlist',
    required: false,
    includeIfNull: false,
  )


  final List<String>? otpSenderAllowlist;



          // minimum: 1
          // maximum: 600
  @JsonKey(
    
    name: r'otp_window_sec',
    required: false,
    includeIfNull: false,
  )


  final int? otpWindowSec;



          // minimum: 1
          // maximum: 10
  @JsonKey(
    
    name: r'max_attempts',
    required: false,
    includeIfNull: false,
  )


  final int? maxAttempts;





    @override
    bool operator ==(Object other) => identical(this, other) || other is MFASitePolicyInput &&
      other.id == id &&
      other.botId == botId &&
      other.domain == domain &&
      other.preferLocalHostProfile == preferLocalHostProfile &&
      other.vaultTotpSecretId == vaultTotpSecretId &&
      other.allowMailOtpMatch == allowMailOtpMatch &&
      other.allowSmsOtpMatch == allowSmsOtpMatch &&
      other.otpSenderAllowlist == otpSenderAllowlist &&
      other.otpWindowSec == otpWindowSec &&
      other.maxAttempts == maxAttempts;

    @override
    int get hashCode =>
        id.hashCode +
        botId.hashCode +
        domain.hashCode +
        preferLocalHostProfile.hashCode +
        vaultTotpSecretId.hashCode +
        allowMailOtpMatch.hashCode +
        allowSmsOtpMatch.hashCode +
        otpSenderAllowlist.hashCode +
        otpWindowSec.hashCode +
        maxAttempts.hashCode;

  factory MFASitePolicyInput.fromJson(Map<String, dynamic> json) => _$MFASitePolicyInputFromJson(json);

  Map<String, dynamic> toJson() => _$MFASitePolicyInputToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


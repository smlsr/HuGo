//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_onboarding_settings_update_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformOnboardingSettingsUpdateRequest {
  /// Returns a new [PlatformOnboardingSettingsUpdateRequest] instance.
  PlatformOnboardingSettingsUpdateRequest({

    required  this.defaultSignupPlanId,

    required  this.defaultJitPlanId,

     this.reason,
  });

      /// Active plan slug (including `blocked`) for new uninvited self-service sign-ups.
  @JsonKey(
    
    name: r'default_signup_plan_id',
    required: true,
    includeIfNull: false,
  )


  final String defaultSignupPlanId;



      /// Active plan slug (including `blocked`) for new uninvited Google/OIDC JIT logins.
  @JsonKey(
    
    name: r'default_jit_plan_id',
    required: true,
    includeIfNull: false,
  )


  final String defaultJitPlanId;



      /// Optional audit reason for changing onboarding defaults.
  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformOnboardingSettingsUpdateRequest &&
      other.defaultSignupPlanId == defaultSignupPlanId &&
      other.defaultJitPlanId == defaultJitPlanId &&
      other.reason == reason;

    @override
    int get hashCode =>
        defaultSignupPlanId.hashCode +
        defaultJitPlanId.hashCode +
        reason.hashCode;

  factory PlatformOnboardingSettingsUpdateRequest.fromJson(Map<String, dynamic> json) => _$PlatformOnboardingSettingsUpdateRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformOnboardingSettingsUpdateRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


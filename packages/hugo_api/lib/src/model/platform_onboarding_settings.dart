//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_onboarding_settings.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformOnboardingSettings {
  /// Returns a new [PlatformOnboardingSettings] instance.
  PlatformOnboardingSettings({

    required  this.defaultSignupPlanId,

     this.defaultSignupPlanName,

    required  this.defaultJitPlanId,

     this.defaultJitPlanName,

    required  this.updatedBy,

    required  this.updatedAt,

    required  this.version,

     this.auditId,
  });

      /// Plan slug assigned to new uninvited email/password sign-ups (any active plan, including `blocked`).
  @JsonKey(
    
    name: r'default_signup_plan_id',
    required: true,
    includeIfNull: false,
  )


  final String defaultSignupPlanId;



      /// Human-readable display name of `default_signup_plan_id`.
  @JsonKey(
    
    name: r'default_signup_plan_name',
    required: false,
    includeIfNull: false,
  )


  final String? defaultSignupPlanName;



      /// Plan slug assigned to new uninvited Google/OIDC JIT sign-ins (any active plan, including `blocked`).
  @JsonKey(
    
    name: r'default_jit_plan_id',
    required: true,
    includeIfNull: false,
  )


  final String defaultJitPlanId;



      /// Human-readable display name of `default_jit_plan_id`.
  @JsonKey(
    
    name: r'default_jit_plan_name',
    required: false,
    includeIfNull: false,
  )


  final String? defaultJitPlanName;



  @JsonKey(
    
    name: r'updated_by',
    required: true,
    includeIfNull: false,
  )


  final String updatedBy;



  @JsonKey(
    
    name: r'updated_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime updatedAt;



          // minimum: 1
  @JsonKey(
    
    name: r'version',
    required: true,
    includeIfNull: false,
  )


  final int version;



      /// Immutable `platform_admin_audit` row ID recorded for the latest update.
  @JsonKey(
    
    name: r'audit_id',
    required: false,
    includeIfNull: false,
  )


  final String? auditId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformOnboardingSettings &&
      other.defaultSignupPlanId == defaultSignupPlanId &&
      other.defaultSignupPlanName == defaultSignupPlanName &&
      other.defaultJitPlanId == defaultJitPlanId &&
      other.defaultJitPlanName == defaultJitPlanName &&
      other.updatedBy == updatedBy &&
      other.updatedAt == updatedAt &&
      other.version == version &&
      other.auditId == auditId;

    @override
    int get hashCode =>
        defaultSignupPlanId.hashCode +
        defaultSignupPlanName.hashCode +
        defaultJitPlanId.hashCode +
        defaultJitPlanName.hashCode +
        updatedBy.hashCode +
        updatedAt.hashCode +
        version.hashCode +
        auditId.hashCode;

  factory PlatformOnboardingSettings.fromJson(Map<String, dynamic> json) => _$PlatformOnboardingSettingsFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformOnboardingSettingsToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


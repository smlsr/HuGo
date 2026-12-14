//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_plan_quotas.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformPlanQuotas {
  /// Returns a new [PlatformPlanQuotas] instance.
  PlatformPlanQuotas({

    required  this.maxBots,

    required  this.maxSeats,

    required  this.maxCompanions,

    required  this.maxAlwaysOn,

    required  this.computerHoursPerMo,

    required  this.maxRoutinesPerBot,

    required  this.monthlyTokenLimit,

    required  this.monthlySpendLimitUsd,

    required  this.inferenceCreditUsd,

    required  this.storageGb,

    required  this.allowedSizes,

    required  this.allowedProviders,

    required  this.hugoInferenceEnabled,

     this.cloudInferenceModels,
  });

          // minimum: 0
  @JsonKey(
    
    name: r'max_bots',
    required: true,
    includeIfNull: false,
  )


  final int maxBots;



          // minimum: 1
  @JsonKey(
    
    name: r'max_seats',
    required: true,
    includeIfNull: false,
  )


  final int maxSeats;



          // minimum: 0
  @JsonKey(
    
    name: r'max_companions',
    required: true,
    includeIfNull: false,
  )


  final int maxCompanions;



          // minimum: 0
  @JsonKey(
    
    name: r'max_always_on',
    required: true,
    includeIfNull: false,
  )


  final int maxAlwaysOn;



          // minimum: 0
  @JsonKey(
    
    name: r'computer_hours_per_mo',
    required: true,
    includeIfNull: false,
  )


  final int computerHoursPerMo;



          // minimum: 0
  @JsonKey(
    
    name: r'max_routines_per_bot',
    required: true,
    includeIfNull: false,
  )


  final int maxRoutinesPerBot;



          // minimum: 0
  @JsonKey(
    
    name: r'monthly_token_limit',
    required: true,
    includeIfNull: false,
  )


  final int monthlyTokenLimit;



          // minimum: 0
  @JsonKey(
    
    name: r'monthly_spend_limit_usd',
    required: true,
    includeIfNull: false,
  )


  final double monthlySpendLimitUsd;



          // minimum: 0
  @JsonKey(
    
    name: r'inference_credit_usd',
    required: true,
    includeIfNull: false,
  )


  final double inferenceCreditUsd;



          // minimum: 0
  @JsonKey(
    
    name: r'storage_gb',
    required: true,
    includeIfNull: false,
  )


  final int storageGb;



  @JsonKey(
    
    name: r'allowed_sizes',
    required: true,
    includeIfNull: false,
  )


  final List<PlatformPlanQuotasAllowedSizesEnum> allowedSizes;



  @JsonKey(
    
    name: r'allowed_providers',
    required: true,
    includeIfNull: false,
  )


  final List<PlatformPlanQuotasAllowedProvidersEnum> allowedProviders;



  @JsonKey(
    
    name: r'hugo_inference_enabled',
    required: true,
    includeIfNull: false,
  )


  final bool hugoInferenceEnabled;



      /// Optional explicit allowlist of Cloud Bifrost Router model IDs enabled for this plan (`CR-034`). Empty array means no Cloud Inference models are enabled on this plan.
  @JsonKey(
    
    name: r'cloud_inference_models',
    required: false,
    includeIfNull: false,
  )


  final List<String>? cloudInferenceModels;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformPlanQuotas &&
      other.maxBots == maxBots &&
      other.maxSeats == maxSeats &&
      other.maxCompanions == maxCompanions &&
      other.maxAlwaysOn == maxAlwaysOn &&
      other.computerHoursPerMo == computerHoursPerMo &&
      other.maxRoutinesPerBot == maxRoutinesPerBot &&
      other.monthlyTokenLimit == monthlyTokenLimit &&
      other.monthlySpendLimitUsd == monthlySpendLimitUsd &&
      other.inferenceCreditUsd == inferenceCreditUsd &&
      other.storageGb == storageGb &&
      other.allowedSizes == allowedSizes &&
      other.allowedProviders == allowedProviders &&
      other.hugoInferenceEnabled == hugoInferenceEnabled &&
      other.cloudInferenceModels == cloudInferenceModels;

    @override
    int get hashCode =>
        maxBots.hashCode +
        maxSeats.hashCode +
        maxCompanions.hashCode +
        maxAlwaysOn.hashCode +
        computerHoursPerMo.hashCode +
        maxRoutinesPerBot.hashCode +
        monthlyTokenLimit.hashCode +
        monthlySpendLimitUsd.hashCode +
        inferenceCreditUsd.hashCode +
        storageGb.hashCode +
        allowedSizes.hashCode +
        allowedProviders.hashCode +
        hugoInferenceEnabled.hashCode +
        cloudInferenceModels.hashCode;

  factory PlatformPlanQuotas.fromJson(Map<String, dynamic> json) => _$PlatformPlanQuotasFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformPlanQuotasToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum PlatformPlanQuotasAllowedSizesEnum {
@JsonValue(r'small')
small(r'small'),
@JsonValue(r'standard')
standard(r'standard'),
@JsonValue(r'large')
large(r'large');

const PlatformPlanQuotasAllowedSizesEnum(this.value);

final String value;

@override
String toString() => value;
}


enum PlatformPlanQuotasAllowedProvidersEnum {
@JsonValue(r'docker')
docker(r'docker'),
@JsonValue(r'e2b')
e2b(r'e2b'),
@JsonValue(r'fly')
fly(r'fly');

const PlatformPlanQuotasAllowedProvidersEnum(this.value);

final String value;

@override
String toString() => value;
}



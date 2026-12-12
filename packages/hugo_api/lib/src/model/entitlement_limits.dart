//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'entitlement_limits.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class EntitlementLimits {
  /// Returns a new [EntitlementLimits] instance.
  EntitlementLimits({

    required  this.maxBots,

    required  this.maxCompanions,

    required  this.maxAlwaysOn,

    required  this.allowedSizes,

    required  this.allowedProviders,

    required  this.computerHoursPerMo,

    required  this.maxRoutinesPerBot,

    required  this.inferenceCreditUsd,
  });

      /// Maximum active (non-deleted) bots permitted for the account.
          // minimum: 0
  @JsonKey(
    
    name: r'max_bots',
    required: true,
    includeIfNull: false,
  )


  final int maxBots;



      /// Maximum non-gone cloud companion computers (HUGO-managed and own-provider combined; local Docker computers are excluded).
          // minimum: 0
  @JsonKey(
    
    name: r'max_companions',
    required: true,
    includeIfNull: false,
  )


  final int maxCompanions;



      /// Maximum always-on cloud companion computers permitted concurrently.
          // minimum: 0
  @JsonKey(
    
    name: r'max_always_on',
    required: true,
    includeIfNull: false,
  )


  final int maxAlwaysOn;



      /// Permitted computer sizes (`small`, `standard`, `large`).
  @JsonKey(
    
    name: r'allowed_sizes',
    required: true,
    includeIfNull: false,
  )


  final List<EntitlementLimitsAllowedSizesEnum> allowedSizes;



      /// Permitted computer providers (`docker`, `e2b`, `fly`).
  @JsonKey(
    
    name: r'allowed_providers',
    required: true,
    includeIfNull: false,
  )


  final List<EntitlementLimitsAllowedProvidersEnum> allowedProviders;



      /// Monthly included cloud companion computer hours (own-provider and local Docker computers consume 0 included hours).
          // minimum: 0
  @JsonKey(
    
    name: r'computer_hours_per_mo',
    required: true,
    includeIfNull: false,
  )


  final int computerHoursPerMo;



      /// Maximum routines permitted per bot (defaults to 50).
          // minimum: 0
  @JsonKey(
    
    name: r'max_routines_per_bot',
    required: true,
    includeIfNull: false,
  )


  final int maxRoutinesPerBot;



      /// Monthly included HUGO Inference credit allowance in USD.
          // minimum: 0
  @JsonKey(
    
    name: r'inference_credit_usd',
    required: true,
    includeIfNull: false,
  )


  final double inferenceCreditUsd;





    @override
    bool operator ==(Object other) => identical(this, other) || other is EntitlementLimits &&
      other.maxBots == maxBots &&
      other.maxCompanions == maxCompanions &&
      other.maxAlwaysOn == maxAlwaysOn &&
      other.allowedSizes == allowedSizes &&
      other.allowedProviders == allowedProviders &&
      other.computerHoursPerMo == computerHoursPerMo &&
      other.maxRoutinesPerBot == maxRoutinesPerBot &&
      other.inferenceCreditUsd == inferenceCreditUsd;

    @override
    int get hashCode =>
        maxBots.hashCode +
        maxCompanions.hashCode +
        maxAlwaysOn.hashCode +
        allowedSizes.hashCode +
        allowedProviders.hashCode +
        computerHoursPerMo.hashCode +
        maxRoutinesPerBot.hashCode +
        inferenceCreditUsd.hashCode;

  factory EntitlementLimits.fromJson(Map<String, dynamic> json) => _$EntitlementLimitsFromJson(json);

  Map<String, dynamic> toJson() => _$EntitlementLimitsToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum EntitlementLimitsAllowedSizesEnum {
@JsonValue(r'small')
small(r'small'),
@JsonValue(r'standard')
standard(r'standard'),
@JsonValue(r'large')
large(r'large');

const EntitlementLimitsAllowedSizesEnum(this.value);

final String value;

@override
String toString() => value;
}


enum EntitlementLimitsAllowedProvidersEnum {
@JsonValue(r'docker')
docker(r'docker'),
@JsonValue(r'e2b')
e2b(r'e2b'),
@JsonValue(r'fly')
fly(r'fly');

const EntitlementLimitsAllowedProvidersEnum(this.value);

final String value;

@override
String toString() => value;
}



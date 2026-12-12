//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'entitlement_usage.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class EntitlementUsage {
  /// Returns a new [EntitlementUsage] instance.
  EntitlementUsage({

    required  this.bots,

    required  this.companions,

    required  this.managedCompanions,

    required  this.ownProviderCompanions,

    required  this.localDockerComputers,

    required  this.alwaysOn,

    required  this.computerHoursUsed,

    required  this.routinesMaxPerBot,

    required  this.inferenceCreditUsedUsd,
  });

      /// Active (non-deleted) bots currently in the account.
          // minimum: 0
  @JsonKey(
    
    name: r'bots',
    required: true,
    includeIfNull: false,
  )


  final int bots;



      /// Non-gone companion computers counted toward `max_companions` (managed + own-provider; local Docker computers are not counted).
          // minimum: 0
  @JsonKey(
    
    name: r'companions',
    required: true,
    includeIfNull: false,
  )


  final int companions;



      /// Non-gone HUGO-managed cloud companion computers (count toward both `max_companions` and included computer hours).
          // minimum: 0
  @JsonKey(
    
    name: r'managed_companions',
    required: true,
    includeIfNull: false,
  )


  final int managedCompanions;



      /// Non-gone companions on the account's own provider connection (count toward `max_companions` but consume 0 included computer hours).
          // minimum: 0
  @JsonKey(
    
    name: r'own_provider_companions',
    required: true,
    includeIfNull: false,
  )


  final int ownProviderCompanions;



      /// Non-gone local Docker computers on the user's own machine (excluded from `max_companions` and included hours).
          // minimum: 0
  @JsonKey(
    
    name: r'local_docker_computers',
    required: true,
    includeIfNull: false,
  )


  final int localDockerComputers;



      /// Non-gone cloud companion computers currently configured with `always_on = true`.
          // minimum: 0
  @JsonKey(
    
    name: r'always_on',
    required: true,
    includeIfNull: false,
  )


  final int alwaysOn;



      /// Included HUGO cloud companion hours consumed in the current UTC billing month (excludes own-provider/BYOK and local Docker usage).
          // minimum: 0
  @JsonKey(
    
    name: r'computer_hours_used',
    required: true,
    includeIfNull: false,
  )


  final double computerHoursUsed;



      /// Highest number of routines currently configured on any single bot in the account.
          // minimum: 0
  @JsonKey(
    
    name: r'routines_max_per_bot',
    required: true,
    includeIfNull: false,
  )


  final int routinesMaxPerBot;



      /// HUGO-cloud-billed inference credit consumed in the current UTC billing month in USD.
          // minimum: 0
  @JsonKey(
    
    name: r'inference_credit_used_usd',
    required: true,
    includeIfNull: false,
  )


  final double inferenceCreditUsedUsd;





    @override
    bool operator ==(Object other) => identical(this, other) || other is EntitlementUsage &&
      other.bots == bots &&
      other.companions == companions &&
      other.managedCompanions == managedCompanions &&
      other.ownProviderCompanions == ownProviderCompanions &&
      other.localDockerComputers == localDockerComputers &&
      other.alwaysOn == alwaysOn &&
      other.computerHoursUsed == computerHoursUsed &&
      other.routinesMaxPerBot == routinesMaxPerBot &&
      other.inferenceCreditUsedUsd == inferenceCreditUsedUsd;

    @override
    int get hashCode =>
        bots.hashCode +
        companions.hashCode +
        managedCompanions.hashCode +
        ownProviderCompanions.hashCode +
        localDockerComputers.hashCode +
        alwaysOn.hashCode +
        computerHoursUsed.hashCode +
        routinesMaxPerBot.hashCode +
        inferenceCreditUsedUsd.hashCode;

  factory EntitlementUsage.fromJson(Map<String, dynamic> json) => _$EntitlementUsageFromJson(json);

  Map<String, dynamic> toJson() => _$EntitlementUsageToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


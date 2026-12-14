//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/platform_plan_status.dart';
import 'package:hugo_api/src/model/platform_plan_billing_interval.dart';
import 'package:hugo_api/src/model/platform_plan_kind.dart';
import 'package:hugo_api/src/model/platform_plan_quotas.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'update_platform_plan_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class UpdatePlatformPlanRequest {
  /// Returns a new [UpdatePlatformPlanRequest] instance.
  UpdatePlatformPlanRequest({

     this.displayName,

     this.description,

     this.kind,

     this.tier,

     this.priceCents,

     this.currency,

     this.billingInterval,

     this.status,

     this.isDefault,

     this.isPublic,

     this.quotas,

     this.reason,
  });

  @JsonKey(
    
    name: r'display_name',
    required: false,
    includeIfNull: false,
  )


  final String? displayName;



  @JsonKey(
    
    name: r'description',
    required: false,
    includeIfNull: false,
  )


  final String? description;



  @JsonKey(
    
    name: r'kind',
    required: false,
    includeIfNull: false,
  )


  final PlatformPlanKind? kind;



  @JsonKey(
    
    name: r'tier',
    required: false,
    includeIfNull: false,
  )


  final String? tier;



          // minimum: 0
  @JsonKey(
    
    name: r'price_cents',
    required: false,
    includeIfNull: false,
  )


  final int? priceCents;



  @JsonKey(
    
    name: r'currency',
    required: false,
    includeIfNull: false,
  )


  final String? currency;



  @JsonKey(
    
    name: r'billing_interval',
    required: false,
    includeIfNull: false,
  )


  final PlatformPlanBillingInterval? billingInterval;



  @JsonKey(
    
    name: r'status',
    required: false,
    includeIfNull: false,
  )


  final PlatformPlanStatus? status;



  @JsonKey(
    
    name: r'is_default',
    required: false,
    includeIfNull: false,
  )


  final bool? isDefault;



  @JsonKey(
    
    name: r'is_public',
    required: false,
    includeIfNull: false,
  )


  final bool? isPublic;



  @JsonKey(
    
    name: r'quotas',
    required: false,
    includeIfNull: false,
  )


  final PlatformPlanQuotas? quotas;



  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;





    @override
    bool operator ==(Object other) => identical(this, other) || other is UpdatePlatformPlanRequest &&
      other.displayName == displayName &&
      other.description == description &&
      other.kind == kind &&
      other.tier == tier &&
      other.priceCents == priceCents &&
      other.currency == currency &&
      other.billingInterval == billingInterval &&
      other.status == status &&
      other.isDefault == isDefault &&
      other.isPublic == isPublic &&
      other.quotas == quotas &&
      other.reason == reason;

    @override
    int get hashCode =>
        displayName.hashCode +
        description.hashCode +
        kind.hashCode +
        tier.hashCode +
        priceCents.hashCode +
        currency.hashCode +
        billingInterval.hashCode +
        status.hashCode +
        isDefault.hashCode +
        isPublic.hashCode +
        quotas.hashCode +
        reason.hashCode;

  factory UpdatePlatformPlanRequest.fromJson(Map<String, dynamic> json) => _$UpdatePlatformPlanRequestFromJson(json);

  Map<String, dynamic> toJson() => _$UpdatePlatformPlanRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


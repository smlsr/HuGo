//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'per_user_budget_config.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PerUserBudgetConfig {
  /// Returns a new [PerUserBudgetConfig] instance.
  PerUserBudgetConfig({

    required  this.enabled,

    required  this.softBudgetCents,

    required  this.hardBudgetCents,

    required  this.version,

     this.updatedBy,

     this.updatedAt,
  });

  @JsonKey(
    
    name: r'enabled',
    required: true,
    includeIfNull: false,
  )


  final bool enabled;



      /// Monthly per-member spend threshold in cents that triggers a once-per-period alert email (0 disables soft email alert).
          // minimum: 0
  @JsonKey(
    
    name: r'soft_budget_cents',
    required: true,
    includeIfNull: false,
  )


  final int softBudgetCents;



      /// Monthly per-member spend cap in cents that stops metered HUGO Cloud usage for that member (0 disables hard stop).
          // minimum: 0
  @JsonKey(
    
    name: r'hard_budget_cents',
    required: true,
    includeIfNull: false,
  )


  final int hardBudgetCents;



          // minimum: 0
  @JsonKey(
    
    name: r'version',
    required: true,
    includeIfNull: false,
  )


  final int version;



  @JsonKey(
    
    name: r'updated_by',
    required: false,
    includeIfNull: false,
  )


  final String? updatedBy;



  @JsonKey(
    
    name: r'updated_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? updatedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PerUserBudgetConfig &&
      other.enabled == enabled &&
      other.softBudgetCents == softBudgetCents &&
      other.hardBudgetCents == hardBudgetCents &&
      other.version == version &&
      other.updatedBy == updatedBy &&
      other.updatedAt == updatedAt;

    @override
    int get hashCode =>
        enabled.hashCode +
        softBudgetCents.hashCode +
        hardBudgetCents.hashCode +
        version.hashCode +
        updatedBy.hashCode +
        updatedAt.hashCode;

  factory PerUserBudgetConfig.fromJson(Map<String, dynamic> json) => _$PerUserBudgetConfigFromJson(json);

  Map<String, dynamic> toJson() => _$PerUserBudgetConfigToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


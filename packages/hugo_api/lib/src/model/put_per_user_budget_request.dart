//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'put_per_user_budget_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PutPerUserBudgetRequest {
  /// Returns a new [PutPerUserBudgetRequest] instance.
  PutPerUserBudgetRequest({

    required  this.enabled,

    required  this.softBudgetCents,

    required  this.hardBudgetCents,

     this.baseVersion,
  });

  @JsonKey(
    
    name: r'enabled',
    required: true,
    includeIfNull: false,
  )


  final bool enabled;



          // minimum: 0
  @JsonKey(
    
    name: r'soft_budget_cents',
    required: true,
    includeIfNull: false,
  )


  final int softBudgetCents;



          // minimum: 0
  @JsonKey(
    
    name: r'hard_budget_cents',
    required: true,
    includeIfNull: false,
  )


  final int hardBudgetCents;



      /// Optional optimistic concurrency version; returns 409 on mismatch when supplied.
          // minimum: 0
  @JsonKey(
    
    name: r'base_version',
    required: false,
    includeIfNull: false,
  )


  final int? baseVersion;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PutPerUserBudgetRequest &&
      other.enabled == enabled &&
      other.softBudgetCents == softBudgetCents &&
      other.hardBudgetCents == hardBudgetCents &&
      other.baseVersion == baseVersion;

    @override
    int get hashCode =>
        enabled.hashCode +
        softBudgetCents.hashCode +
        hardBudgetCents.hashCode +
        baseVersion.hashCode;

  factory PutPerUserBudgetRequest.fromJson(Map<String, dynamic> json) => _$PutPerUserBudgetRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PutPerUserBudgetRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


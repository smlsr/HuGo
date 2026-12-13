//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/discovered_integration.dart';
import 'package:hugo_api/src/model/integration_domain_policy.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'integration_decision_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class IntegrationDecisionResponse {
  /// Returns a new [IntegrationDecisionResponse] instance.
  IntegrationDecisionResponse({

    required  this.integration,

     this.policy,
  });

  @JsonKey(
    
    name: r'integration',
    required: true,
    includeIfNull: false,
  )


  final DiscoveredIntegration integration;



  @JsonKey(
    
    name: r'policy',
    required: false,
    includeIfNull: false,
  )


  final IntegrationDomainPolicy? policy;





    @override
    bool operator ==(Object other) => identical(this, other) || other is IntegrationDecisionResponse &&
      other.integration == integration &&
      other.policy == policy;

    @override
    int get hashCode =>
        integration.hashCode +
        policy.hashCode;

  factory IntegrationDecisionResponse.fromJson(Map<String, dynamic> json) => _$IntegrationDecisionResponseFromJson(json);

  Map<String, dynamic> toJson() => _$IntegrationDecisionResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


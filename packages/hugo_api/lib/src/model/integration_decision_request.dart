//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'integration_decision_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class IntegrationDecisionRequest {
  /// Returns a new [IntegrationDecisionRequest] instance.
  IntegrationDecisionRequest({

    required  this.decision,

     this.reason,

     this.botId,
  });

  @JsonKey(
    
    name: r'decision',
    required: true,
    includeIfNull: false,
  )


  final IntegrationDecisionRequestDecisionEnum decision;



  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;



  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is IntegrationDecisionRequest &&
      other.decision == decision &&
      other.reason == reason &&
      other.botId == botId;

    @override
    int get hashCode =>
        decision.hashCode +
        reason.hashCode +
        botId.hashCode;

  factory IntegrationDecisionRequest.fromJson(Map<String, dynamic> json) => _$IntegrationDecisionRequestFromJson(json);

  Map<String, dynamic> toJson() => _$IntegrationDecisionRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum IntegrationDecisionRequestDecisionEnum {
@JsonValue(r'approve')
approve(r'approve'),
@JsonValue(r'deny')
deny(r'deny'),
@JsonValue(r'deny_and_force_browser')
denyAndForceBrowser(r'deny_and_force_browser');

const IntegrationDecisionRequestDecisionEnum(this.value);

final String value;

@override
String toString() => value;
}



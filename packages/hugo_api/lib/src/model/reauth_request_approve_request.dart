//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/reauth_decision.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'reauth_request_approve_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ReauthRequestApproveRequest {
  /// Returns a new [ReauthRequestApproveRequest] instance.
  ReauthRequestApproveRequest({

    required  this.decision,

     this.reason,
  });

  @JsonKey(
    
    name: r'decision',
    required: true,
    includeIfNull: false,
  )


  final ReauthDecision decision;



  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ReauthRequestApproveRequest &&
      other.decision == decision &&
      other.reason == reason;

    @override
    int get hashCode =>
        decision.hashCode +
        reason.hashCode;

  factory ReauthRequestApproveRequest.fromJson(Map<String, dynamic> json) => _$ReauthRequestApproveRequestFromJson(json);

  Map<String, dynamic> toJson() => _$ReauthRequestApproveRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


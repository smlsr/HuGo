//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/peer_request_decision.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'peer_request_decision_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PeerRequestDecisionRequest {
  /// Returns a new [PeerRequestDecisionRequest] instance.
  PeerRequestDecisionRequest({

    required  this.decision,

     this.note,
  });

  @JsonKey(
    
    name: r'decision',
    required: true,
    includeIfNull: false,
  )


  final PeerRequestDecision decision;



  @JsonKey(
    
    name: r'note',
    required: false,
    includeIfNull: false,
  )


  final String? note;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PeerRequestDecisionRequest &&
      other.decision == decision &&
      other.note == note;

    @override
    int get hashCode =>
        decision.hashCode +
        note.hashCode;

  factory PeerRequestDecisionRequest.fromJson(Map<String, dynamic> json) => _$PeerRequestDecisionRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PeerRequestDecisionRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


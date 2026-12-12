//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'approve_knowledge_proposal_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ApproveKnowledgeProposalRequest {
  /// Returns a new [ApproveKnowledgeProposalRequest] instance.
  ApproveKnowledgeProposalRequest({

    required  this.expectedRev,
  });

          // minimum: 1
  @JsonKey(
    
    name: r'expected_rev',
    required: true,
    includeIfNull: false,
  )


  final int expectedRev;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ApproveKnowledgeProposalRequest &&
      other.expectedRev == expectedRev;

    @override
    int get hashCode =>
        expectedRev.hashCode;

  factory ApproveKnowledgeProposalRequest.fromJson(Map<String, dynamic> json) => _$ApproveKnowledgeProposalRequestFromJson(json);

  Map<String, dynamic> toJson() => _$ApproveKnowledgeProposalRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


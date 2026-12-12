//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'undo_knowledge_entry_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class UndoKnowledgeEntryRequest {
  /// Returns a new [UndoKnowledgeEntryRequest] instance.
  UndoKnowledgeEntryRequest({

     this.targetRev,

     this.revisionId,

     this.expectedRev,

     this.archiveOnRev1,
  });

          // minimum: 0
  @JsonKey(
    
    name: r'target_rev',
    required: false,
    includeIfNull: false,
  )


  final int? targetRev;



  @JsonKey(
    
    name: r'revision_id',
    required: false,
    includeIfNull: false,
  )


  final String? revisionId;



          // minimum: 1
  @JsonKey(
    
    name: r'expected_rev',
    required: false,
    includeIfNull: false,
  )


  final int? expectedRev;



  @JsonKey(
    
    name: r'archive_on_rev1',
    required: false,
    includeIfNull: false,
  )


  final bool? archiveOnRev1;





    @override
    bool operator ==(Object other) => identical(this, other) || other is UndoKnowledgeEntryRequest &&
      other.targetRev == targetRev &&
      other.revisionId == revisionId &&
      other.expectedRev == expectedRev &&
      other.archiveOnRev1 == archiveOnRev1;

    @override
    int get hashCode =>
        targetRev.hashCode +
        revisionId.hashCode +
        expectedRev.hashCode +
        archiveOnRev1.hashCode;

  factory UndoKnowledgeEntryRequest.fromJson(Map<String, dynamic> json) => _$UndoKnowledgeEntryRequestFromJson(json);

  Map<String, dynamic> toJson() => _$UndoKnowledgeEntryRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


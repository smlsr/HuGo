//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/research_note_confidence.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'gatherer_note.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class GathererNote {
  /// Returns a new [GathererNote] instance.
  GathererNote({

    required  this.id,

    required  this.bundleId,

     this.sourceId,

    required  this.subQuestionIdx,

    required  this.claim,

    required  this.excerpt,

    required  this.confidence,

    required  this.createdAt,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'bundle_id',
    required: true,
    includeIfNull: false,
  )


  final String bundleId;



  @JsonKey(
    
    name: r'source_id',
    required: false,
    includeIfNull: false,
  )


  final String? sourceId;



          // minimum: 0
  @JsonKey(
    
    name: r'sub_question_idx',
    required: true,
    includeIfNull: false,
  )


  final int subQuestionIdx;



  @JsonKey(
    
    name: r'claim',
    required: true,
    includeIfNull: false,
  )


  final String claim;



  @JsonKey(
    
    name: r'excerpt',
    required: true,
    includeIfNull: false,
  )


  final String excerpt;



  @JsonKey(
    
    name: r'confidence',
    required: true,
    includeIfNull: false,
  )


  final ResearchNoteConfidence confidence;



  @JsonKey(
    
    name: r'created_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime createdAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is GathererNote &&
      other.id == id &&
      other.bundleId == bundleId &&
      other.sourceId == sourceId &&
      other.subQuestionIdx == subQuestionIdx &&
      other.claim == claim &&
      other.excerpt == excerpt &&
      other.confidence == confidence &&
      other.createdAt == createdAt;

    @override
    int get hashCode =>
        id.hashCode +
        bundleId.hashCode +
        sourceId.hashCode +
        subQuestionIdx.hashCode +
        claim.hashCode +
        excerpt.hashCode +
        confidence.hashCode +
        createdAt.hashCode;

  factory GathererNote.fromJson(Map<String, dynamic> json) => _$GathererNoteFromJson(json);

  Map<String, dynamic> toJson() => _$GathererNoteToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


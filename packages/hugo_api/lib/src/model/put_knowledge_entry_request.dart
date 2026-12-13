//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/knowledge_layer.dart';
import 'package:hugo_api/src/model/knowledge_status.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'put_knowledge_entry_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PutKnowledgeEntryRequest {
  /// Returns a new [PutKnowledgeEntryRequest] instance.
  PutKnowledgeEntryRequest({

     this.entryId,

    required  this.layer,

     this.scopeId,

    required  this.key,

     this.title,

    required  this.content,

     this.summary,

    required  this.baseRev,

     this.status,

     this.runId,

     this.botId,
  });

      /// Optional existing entry ULID to update (or explicit ULID on creation).
  @JsonKey(
    
    name: r'entry_id',
    required: false,
    includeIfNull: false,
  )


  final String? entryId;



  @JsonKey(
    
    name: r'layer',
    required: true,
    includeIfNull: false,
  )


  final KnowledgeLayer layer;



      /// Layer scope identifier (optional for `global_knowledge`, which defaults to the caller's account ULID).
  @JsonKey(
    
    name: r'scope_id',
    required: false,
    includeIfNull: false,
  )


  final String? scopeId;



  @JsonKey(
    
    name: r'key',
    required: true,
    includeIfNull: false,
  )


  final String key;



  @JsonKey(
    
    name: r'title',
    required: false,
    includeIfNull: false,
  )


  final String? title;



  @JsonKey(
    
    name: r'content',
    required: true,
    includeIfNull: false,
  )


  final String content;



  @JsonKey(
    
    name: r'summary',
    required: false,
    includeIfNull: false,
  )


  final String? summary;



          // minimum: 0
  @JsonKey(
    
    name: r'base_rev',
    required: true,
    includeIfNull: false,
  )


  final int baseRev;



  @JsonKey(
    
    name: r'status',
    required: false,
    includeIfNull: false,
  )


  final KnowledgeStatus? status;



  @JsonKey(
    
    name: r'run_id',
    required: false,
    includeIfNull: false,
  )


  final String? runId;



  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PutKnowledgeEntryRequest &&
      other.entryId == entryId &&
      other.layer == layer &&
      other.scopeId == scopeId &&
      other.key == key &&
      other.title == title &&
      other.content == content &&
      other.summary == summary &&
      other.baseRev == baseRev &&
      other.status == status &&
      other.runId == runId &&
      other.botId == botId;

    @override
    int get hashCode =>
        entryId.hashCode +
        layer.hashCode +
        scopeId.hashCode +
        key.hashCode +
        title.hashCode +
        content.hashCode +
        summary.hashCode +
        baseRev.hashCode +
        status.hashCode +
        runId.hashCode +
        botId.hashCode;

  factory PutKnowledgeEntryRequest.fromJson(Map<String, dynamic> json) => _$PutKnowledgeEntryRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PutKnowledgeEntryRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


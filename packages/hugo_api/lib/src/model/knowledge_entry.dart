//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/knowledge_layer.dart';
import 'package:hugo_api/src/model/knowledge_status.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'knowledge_entry.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class KnowledgeEntry {
  /// Returns a new [KnowledgeEntry] instance.
  KnowledgeEntry({

    required  this.id,

    required  this.layer,

    required  this.scopeId,

    required  this.key,

    required  this.title,

    required  this.content,

    required  this.status,

    required  this.rev,

     this.sourceRunId,

     this.sourceBotId,

    required  this.updatedBy,

     this.approvedBy,

    required  this.updatedAt,

    required  this.createdAt,
  });

      /// Canonical ULID identifying this knowledge entry.
  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'layer',
    required: true,
    includeIfNull: false,
  )


  final KnowledgeLayer layer;



      /// Layer scope identifier (bot ULID, task/routine/skill key, or account ULID).
  @JsonKey(
    
    name: r'scope_id',
    required: true,
    includeIfNull: false,
  )


  final String scopeId;



      /// Logical slash-separated knowledge entry key unique within `(account, layer, scope_id)`.
  @JsonKey(
    
    name: r'key',
    required: true,
    includeIfNull: false,
  )


  final String key;



      /// Human-readable secret-scrubbed title.
  @JsonKey(
    
    name: r'title',
    required: true,
    includeIfNull: false,
  )


  final String title;



      /// Secret-scrubbed Markdown or text body of the knowledge entry.
  @JsonKey(
    
    name: r'content',
    required: true,
    includeIfNull: false,
  )


  final String content;



  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final KnowledgeStatus status;



      /// Monotonic optimistic-concurrency revision counter.
          // minimum: 1
  @JsonKey(
    
    name: r'rev',
    required: true,
    includeIfNull: false,
  )


  final int rev;



      /// Optional originating run ULID.
  @JsonKey(
    
    name: r'source_run_id',
    required: false,
    includeIfNull: false,
  )


  final String? sourceRunId;



      /// Optional originating bot ULID.
  @JsonKey(
    
    name: r'source_bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? sourceBotId;



      /// Canonical actor label that produced the latest revision.
  @JsonKey(
    
    name: r'updated_by',
    required: true,
    includeIfNull: false,
  )


  final String updatedBy;



      /// Optional ULID of the org admin/owner who approved the entry.
  @JsonKey(
    
    name: r'approved_by',
    required: false,
    includeIfNull: false,
  )


  final String? approvedBy;



      /// UTC RFC 3339 timestamp of the latest revision.
  @JsonKey(
    
    name: r'updated_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime updatedAt;



      /// UTC RFC 3339 timestamp when the entry was created.
  @JsonKey(
    
    name: r'created_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime createdAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is KnowledgeEntry &&
      other.id == id &&
      other.layer == layer &&
      other.scopeId == scopeId &&
      other.key == key &&
      other.title == title &&
      other.content == content &&
      other.status == status &&
      other.rev == rev &&
      other.sourceRunId == sourceRunId &&
      other.sourceBotId == sourceBotId &&
      other.updatedBy == updatedBy &&
      other.approvedBy == approvedBy &&
      other.updatedAt == updatedAt &&
      other.createdAt == createdAt;

    @override
    int get hashCode =>
        id.hashCode +
        layer.hashCode +
        scopeId.hashCode +
        key.hashCode +
        title.hashCode +
        content.hashCode +
        status.hashCode +
        rev.hashCode +
        sourceRunId.hashCode +
        sourceBotId.hashCode +
        updatedBy.hashCode +
        approvedBy.hashCode +
        updatedAt.hashCode +
        createdAt.hashCode;

  factory KnowledgeEntry.fromJson(Map<String, dynamic> json) => _$KnowledgeEntryFromJson(json);

  Map<String, dynamic> toJson() => _$KnowledgeEntryToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


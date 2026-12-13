//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/knowledge_layer.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'knowledge_revision.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class KnowledgeRevision {
  /// Returns a new [KnowledgeRevision] instance.
  KnowledgeRevision({

    required  this.id,

    required  this.entryId,

    required  this.layer,

    required  this.scopeId,

    required  this.key,

    required  this.rev,

     this.before,

    required  this.after,

    required  this.summary,

     this.runId,

    required  this.actor,

    required  this.createdAt,
  });

      /// Canonical ULID identifying this append-only revision row.
  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



      /// Parent knowledge entry ULID.
  @JsonKey(
    
    name: r'entry_id',
    required: true,
    includeIfNull: false,
  )


  final String entryId;



  @JsonKey(
    
    name: r'layer',
    required: true,
    includeIfNull: false,
  )


  final KnowledgeLayer layer;



  @JsonKey(
    
    name: r'scope_id',
    required: true,
    includeIfNull: false,
  )


  final String scopeId;



  @JsonKey(
    
    name: r'key',
    required: true,
    includeIfNull: false,
  )


  final String key;



          // minimum: 1
  @JsonKey(
    
    name: r'rev',
    required: true,
    includeIfNull: false,
  )


  final int rev;



      /// Secret-scrubbed content before the revision (omitted on initial creation).
  @JsonKey(
    
    name: r'before',
    required: false,
    includeIfNull: false,
  )


  final String? before;



      /// Secret-scrubbed content after the revision.
  @JsonKey(
    
    name: r'after',
    required: true,
    includeIfNull: false,
  )


  final String after;



      /// Secret-scrubbed change summary or rationale.
  @JsonKey(
    
    name: r'summary',
    required: true,
    includeIfNull: false,
  )


  final String summary;



  @JsonKey(
    
    name: r'run_id',
    required: false,
    includeIfNull: false,
  )


  final String? runId;



  @JsonKey(
    
    name: r'actor',
    required: true,
    includeIfNull: false,
  )


  final String actor;



  @JsonKey(
    
    name: r'created_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime createdAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is KnowledgeRevision &&
      other.id == id &&
      other.entryId == entryId &&
      other.layer == layer &&
      other.scopeId == scopeId &&
      other.key == key &&
      other.rev == rev &&
      other.before == before &&
      other.after == after &&
      other.summary == summary &&
      other.runId == runId &&
      other.actor == actor &&
      other.createdAt == createdAt;

    @override
    int get hashCode =>
        id.hashCode +
        entryId.hashCode +
        layer.hashCode +
        scopeId.hashCode +
        key.hashCode +
        rev.hashCode +
        before.hashCode +
        after.hashCode +
        summary.hashCode +
        runId.hashCode +
        actor.hashCode +
        createdAt.hashCode;

  factory KnowledgeRevision.fromJson(Map<String, dynamic> json) => _$KnowledgeRevisionFromJson(json);

  Map<String, dynamic> toJson() => _$KnowledgeRevisionToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


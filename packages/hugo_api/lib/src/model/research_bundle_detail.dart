//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/research_contradiction.dart';
import 'package:hugo_api/src/model/research_artifact_format.dart';
import 'package:hugo_api/src/model/research_status.dart';
import 'package:hugo_api/src/model/gatherer_note.dart';
import 'package:hugo_api/src/model/gatherer_source.dart';
import 'package:hugo_api/src/model/storage_tier.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'research_bundle_detail.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ResearchBundleDetail {
  /// Returns a new [ResearchBundleDetail] instance.
  ResearchBundleDetail({

    required  this.id,

    required  this.botId,

     this.conversationId,

     this.runId,

    required  this.title,

    required  this.query,

    required  this.status,

    required  this.subQuestions,

    required  this.contradictions,

     this.artifactBlobSha,

    required  this.artifactFormat,

    required  this.storageTier,

     this.sourceCount,

     this.noteCount,

     this.dispatchMode,

     this.exportUrl,

     this.exportExpiresAt,

    required  this.sources,

    required  this.notes,

    required  this.createdAt,

    required  this.updatedAt,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'bot_id',
    required: true,
    includeIfNull: false,
  )


  final String botId;



  @JsonKey(
    
    name: r'conversation_id',
    required: false,
    includeIfNull: false,
  )


  final String? conversationId;



  @JsonKey(
    
    name: r'run_id',
    required: false,
    includeIfNull: false,
  )


  final String? runId;



  @JsonKey(
    
    name: r'title',
    required: true,
    includeIfNull: false,
  )


  final String title;



  @JsonKey(
    
    name: r'query',
    required: true,
    includeIfNull: false,
  )


  final String query;



  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final ResearchStatus status;



  @JsonKey(
    
    name: r'sub_questions',
    required: true,
    includeIfNull: false,
  )


  final List<String> subQuestions;



  @JsonKey(
    
    name: r'contradictions',
    required: true,
    includeIfNull: false,
  )


  final List<ResearchContradiction> contradictions;



  @JsonKey(
    
    name: r'artifact_blob_sha',
    required: false,
    includeIfNull: false,
  )


  final String? artifactBlobSha;



  @JsonKey(
    
    name: r'artifact_format',
    required: true,
    includeIfNull: false,
  )


  final ResearchArtifactFormat artifactFormat;



  @JsonKey(
    
    name: r'storage_tier',
    required: true,
    includeIfNull: false,
  )


  final StorageTier storageTier;



          // minimum: 0
  @JsonKey(
    
    name: r'source_count',
    required: false,
    includeIfNull: false,
  )


  final int? sourceCount;



          // minimum: 0
  @JsonKey(
    
    name: r'note_count',
    required: false,
    includeIfNull: false,
  )


  final int? noteCount;



      /// Indicates how execution was dispatched (`forwarded` to active companion, `queued` for offline companion, or `local` cloud gatherer).
  @JsonKey(
    
    name: r'dispatch_mode',
    required: false,
    includeIfNull: false,
  )


  final ResearchBundleDetailDispatchModeEnum? dispatchMode;



      /// Optional short-lived pre-signed Cloud GET URL for the persisted deliverable blob.
  @JsonKey(
    
    name: r'export_url',
    required: false,
    includeIfNull: false,
  )


  final String? exportUrl;



      /// UTC expiry timestamp of `export_url`.
  @JsonKey(
    
    name: r'export_expires_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? exportExpiresAt;



  @JsonKey(
    
    name: r'sources',
    required: true,
    includeIfNull: false,
  )


  final List<GathererSource> sources;



  @JsonKey(
    
    name: r'notes',
    required: true,
    includeIfNull: false,
  )


  final List<GathererNote> notes;



  @JsonKey(
    
    name: r'created_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime createdAt;



  @JsonKey(
    
    name: r'updated_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime updatedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ResearchBundleDetail &&
      other.id == id &&
      other.botId == botId &&
      other.conversationId == conversationId &&
      other.runId == runId &&
      other.title == title &&
      other.query == query &&
      other.status == status &&
      other.subQuestions == subQuestions &&
      other.contradictions == contradictions &&
      other.artifactBlobSha == artifactBlobSha &&
      other.artifactFormat == artifactFormat &&
      other.storageTier == storageTier &&
      other.sourceCount == sourceCount &&
      other.noteCount == noteCount &&
      other.dispatchMode == dispatchMode &&
      other.exportUrl == exportUrl &&
      other.exportExpiresAt == exportExpiresAt &&
      other.sources == sources &&
      other.notes == notes &&
      other.createdAt == createdAt &&
      other.updatedAt == updatedAt;

    @override
    int get hashCode =>
        id.hashCode +
        botId.hashCode +
        conversationId.hashCode +
        runId.hashCode +
        title.hashCode +
        query.hashCode +
        status.hashCode +
        subQuestions.hashCode +
        contradictions.hashCode +
        artifactBlobSha.hashCode +
        artifactFormat.hashCode +
        storageTier.hashCode +
        sourceCount.hashCode +
        noteCount.hashCode +
        dispatchMode.hashCode +
        exportUrl.hashCode +
        exportExpiresAt.hashCode +
        sources.hashCode +
        notes.hashCode +
        createdAt.hashCode +
        updatedAt.hashCode;

  factory ResearchBundleDetail.fromJson(Map<String, dynamic> json) => _$ResearchBundleDetailFromJson(json);

  Map<String, dynamic> toJson() => _$ResearchBundleDetailToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

/// Indicates how execution was dispatched (`forwarded` to active companion, `queued` for offline companion, or `local` cloud gatherer).
enum ResearchBundleDetailDispatchModeEnum {
@JsonValue(r'forwarded')
forwarded(r'forwarded'),
@JsonValue(r'queued')
queued(r'queued'),
@JsonValue(r'local')
local(r'local');

const ResearchBundleDetailDispatchModeEnum(this.value);

final String value;

@override
String toString() => value;
}



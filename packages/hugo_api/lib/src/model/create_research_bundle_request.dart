//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/research_artifact_format.dart';
import 'package:hugo_api/src/model/storage_tier.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'create_research_bundle_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class CreateResearchBundleRequest {
  /// Returns a new [CreateResearchBundleRequest] instance.
  CreateResearchBundleRequest({

    required  this.botId,

    required  this.title,

    required  this.query,

     this.conversationId,

     this.runId,

     this.deviceId,

     this.subQuestions,

     this.artifactFormat,

     this.storageTier,
  });

  @JsonKey(
    
    name: r'bot_id',
    required: true,
    includeIfNull: false,
  )


  final String botId;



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
    
    name: r'device_id',
    required: false,
    includeIfNull: false,
  )


  final String? deviceId;



  @JsonKey(
    
    name: r'sub_questions',
    required: false,
    includeIfNull: false,
  )


  final List<String>? subQuestions;



  @JsonKey(
    
    name: r'artifact_format',
    required: false,
    includeIfNull: false,
  )


  final ResearchArtifactFormat? artifactFormat;



  @JsonKey(
    
    name: r'storage_tier',
    required: false,
    includeIfNull: false,
  )


  final StorageTier? storageTier;





    @override
    bool operator ==(Object other) => identical(this, other) || other is CreateResearchBundleRequest &&
      other.botId == botId &&
      other.title == title &&
      other.query == query &&
      other.conversationId == conversationId &&
      other.runId == runId &&
      other.deviceId == deviceId &&
      other.subQuestions == subQuestions &&
      other.artifactFormat == artifactFormat &&
      other.storageTier == storageTier;

    @override
    int get hashCode =>
        botId.hashCode +
        title.hashCode +
        query.hashCode +
        conversationId.hashCode +
        runId.hashCode +
        deviceId.hashCode +
        subQuestions.hashCode +
        artifactFormat.hashCode +
        storageTier.hashCode;

  factory CreateResearchBundleRequest.fromJson(Map<String, dynamic> json) => _$CreateResearchBundleRequestFromJson(json);

  Map<String, dynamic> toJson() => _$CreateResearchBundleRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


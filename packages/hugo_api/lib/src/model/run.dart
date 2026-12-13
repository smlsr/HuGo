//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'run.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class Run {
  /// Returns a new [Run] instance.
  Run({

     this.id,

     this.taskName,

     this.taskSlug,

     this.promptPackSha,

     this.botId,

     this.conversationId,

     this.origin,

     this.parentRun,

     this.status,

     this.fence,

     this.usage,

     this.startedAt,

     this.endedAt,

     this.selectionId,

     this.selectionMode,

     this.profileId,

     this.resolvedModel,

     this.reasoningEffort,
  });

  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



      /// Human task name when the run is a named task (CR-018).
  @JsonKey(
    
    name: r'task_name',
    required: false,
    includeIfNull: false,
  )


  final String? taskName;



      /// Task slug; the run is addressable as `@handle/task_slug`.
  @JsonKey(
    
    name: r'task_slug',
    required: false,
    includeIfNull: false,
  )


  final String? taskSlug;



      /// sha256 of the prompt pack the run used (CR-018).
  @JsonKey(
    
    name: r'prompt_pack_sha',
    required: false,
    includeIfNull: false,
  )


  final String? promptPackSha;



  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



  @JsonKey(
    
    name: r'conversation_id',
    required: false,
    includeIfNull: false,
  )


  final String? conversationId;



  @JsonKey(
    
    name: r'origin',
    required: false,
    includeIfNull: false,
  )


  final String? origin;



  @JsonKey(
    
    name: r'parent_run',
    required: false,
    includeIfNull: false,
  )


  final String? parentRun;



  @JsonKey(
    
    name: r'status',
    required: false,
    includeIfNull: false,
  )


  final String? status;



  @JsonKey(
    
    name: r'fence',
    required: false,
    includeIfNull: false,
  )


  final int? fence;



  @JsonKey(
    
    name: r'usage',
    required: false,
    includeIfNull: false,
  )


  final Object? usage;



  @JsonKey(
    
    name: r'started_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? startedAt;



  @JsonKey(
    
    name: r'ended_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? endedAt;



      /// CR-010 pre-flight model selection receipt ULID attached to the run.
  @JsonKey(
    
    name: r'selection_id',
    required: false,
    includeIfNull: false,
  )


  final String? selectionId;



      /// CR-010 model selection mode requested for the run (cloud, profile, or manual).
  @JsonKey(
    
    name: r'selection_mode',
    required: false,
    includeIfNull: false,
  )


  final String? selectionMode;



      /// CR-010 model profile ULID when selection_mode is profile.
  @JsonKey(
    
    name: r'profile_id',
    required: false,
    includeIfNull: false,
  )


  final String? profileId;



      /// CR-010 canonical namespaced model ref resolved for the run (cloud:<provider>/<model> or local:<engine>/<model>).
  @JsonKey(
    
    name: r'resolved_model',
    required: false,
    includeIfNull: false,
  )


  final String? resolvedModel;



      /// CR-010 resolved reasoning effort applied to the run (auto, none, low, medium, high, or max).
  @JsonKey(
    
    name: r'reasoning_effort',
    required: false,
    includeIfNull: false,
  )


  final String? reasoningEffort;





    @override
    bool operator ==(Object other) => identical(this, other) || other is Run &&
      other.id == id &&
      other.taskName == taskName &&
      other.taskSlug == taskSlug &&
      other.promptPackSha == promptPackSha &&
      other.botId == botId &&
      other.conversationId == conversationId &&
      other.origin == origin &&
      other.parentRun == parentRun &&
      other.status == status &&
      other.fence == fence &&
      other.usage == usage &&
      other.startedAt == startedAt &&
      other.endedAt == endedAt &&
      other.selectionId == selectionId &&
      other.selectionMode == selectionMode &&
      other.profileId == profileId &&
      other.resolvedModel == resolvedModel &&
      other.reasoningEffort == reasoningEffort;

    @override
    int get hashCode =>
        id.hashCode +
        taskName.hashCode +
        taskSlug.hashCode +
        promptPackSha.hashCode +
        botId.hashCode +
        conversationId.hashCode +
        origin.hashCode +
        parentRun.hashCode +
        status.hashCode +
        fence.hashCode +
        (usage == null ? 0 : usage.hashCode) +
        startedAt.hashCode +
        endedAt.hashCode +
        selectionId.hashCode +
        selectionMode.hashCode +
        profileId.hashCode +
        resolvedModel.hashCode +
        reasoningEffort.hashCode;

  factory Run.fromJson(Map<String, dynamic> json) => _$RunFromJson(json);

  Map<String, dynamic> toJson() => _$RunToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


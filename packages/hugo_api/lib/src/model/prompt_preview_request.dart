//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/prompt_scenario.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'prompt_preview_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PromptPreviewRequest {
  /// Returns a new [PromptPreviewRequest] instance.
  PromptPreviewRequest({

     this.botId,

    required  this.scenario,

     this.channelId,

     this.boardId,

     this.routineId,

     this.taskSlug,

     this.timezone,

     this.at,

     this.sampleVars,

     this.draftOverrideIds,
  });

      /// Optional workspace bot ULID, or \"generic\" (or omitted/empty) to preview prompts with generic default assistant context without requiring a bot.
  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



  @JsonKey(
    
    name: r'scenario',
    required: true,
    includeIfNull: false,
  )


  final PromptScenario scenario;



  @JsonKey(
    
    name: r'channel_id',
    required: false,
    includeIfNull: false,
  )


  final String? channelId;



  @JsonKey(
    
    name: r'board_id',
    required: false,
    includeIfNull: false,
  )


  final String? boardId;



  @JsonKey(
    
    name: r'routine_id',
    required: false,
    includeIfNull: false,
  )


  final String? routineId;



  @JsonKey(
    
    name: r'task_slug',
    required: false,
    includeIfNull: false,
  )


  final String? taskSlug;



  @JsonKey(
    
    name: r'timezone',
    required: false,
    includeIfNull: false,
  )


  final String? timezone;



      /// Simulated now (defaults to server now).
  @JsonKey(
    
    name: r'at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? at;



  @JsonKey(
    
    name: r'sample_vars',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? sampleVars;



  @JsonKey(
    
    name: r'draft_override_ids',
    required: false,
    includeIfNull: false,
  )


  final List<String>? draftOverrideIds;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PromptPreviewRequest &&
      other.botId == botId &&
      other.scenario == scenario &&
      other.channelId == channelId &&
      other.boardId == boardId &&
      other.routineId == routineId &&
      other.taskSlug == taskSlug &&
      other.timezone == timezone &&
      other.at == at &&
      other.sampleVars == sampleVars &&
      other.draftOverrideIds == draftOverrideIds;

    @override
    int get hashCode =>
        botId.hashCode +
        scenario.hashCode +
        channelId.hashCode +
        boardId.hashCode +
        routineId.hashCode +
        taskSlug.hashCode +
        timezone.hashCode +
        at.hashCode +
        sampleVars.hashCode +
        draftOverrideIds.hashCode;

  factory PromptPreviewRequest.fromJson(Map<String, dynamic> json) => _$PromptPreviewRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PromptPreviewRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


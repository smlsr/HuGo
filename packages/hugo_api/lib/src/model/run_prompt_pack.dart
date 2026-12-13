//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/prompt_side_call_trace.dart';
import 'package:hugo_api/src/model/pipeline_stage_trace.dart';
import 'package:hugo_api/src/model/prompt_scenario.dart';
import 'package:hugo_api/src/model/prompt_block.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'run_prompt_pack.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class RunPromptPack {
  /// Returns a new [RunPromptPack] instance.
  RunPromptPack({

    required  this.runId,

     this.botId,

    required  this.packSha,

     this.assembledAt,

     this.timezone,

     this.scenario,

    required  this.blocks,

     this.stages,

     this.sideCalls,
  });

  @JsonKey(
    
    name: r'run_id',
    required: true,
    includeIfNull: false,
  )


  final String runId;



  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



  @JsonKey(
    
    name: r'pack_sha',
    required: true,
    includeIfNull: false,
  )


  final String packSha;



  @JsonKey(
    
    name: r'assembled_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? assembledAt;



  @JsonKey(
    
    name: r'timezone',
    required: false,
    includeIfNull: false,
  )


  final String? timezone;



  @JsonKey(
    
    name: r'scenario',
    required: false,
    includeIfNull: false,
  )


  final PromptScenario? scenario;



  @JsonKey(
    
    name: r'blocks',
    required: true,
    includeIfNull: false,
  )


  final List<PromptBlock> blocks;



  @JsonKey(
    
    name: r'stages',
    required: false,
    includeIfNull: false,
  )


  final List<PipelineStageTrace>? stages;



  @JsonKey(
    
    name: r'side_calls',
    required: false,
    includeIfNull: false,
  )


  final List<PromptSideCallTrace>? sideCalls;





    @override
    bool operator ==(Object other) => identical(this, other) || other is RunPromptPack &&
      other.runId == runId &&
      other.botId == botId &&
      other.packSha == packSha &&
      other.assembledAt == assembledAt &&
      other.timezone == timezone &&
      other.scenario == scenario &&
      other.blocks == blocks &&
      other.stages == stages &&
      other.sideCalls == sideCalls;

    @override
    int get hashCode =>
        runId.hashCode +
        botId.hashCode +
        packSha.hashCode +
        assembledAt.hashCode +
        timezone.hashCode +
        scenario.hashCode +
        blocks.hashCode +
        stages.hashCode +
        sideCalls.hashCode;

  factory RunPromptPack.fromJson(Map<String, dynamic> json) => _$RunPromptPackFromJson(json);

  Map<String, dynamic> toJson() => _$RunPromptPackToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/routine_trigger.dart';
import 'package:hugo_api/src/model/routine_step.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'routine.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class Routine {
  /// Returns a new [Routine] instance.
  Routine({

     this.id,

     this.botId,

     this.name,

     this.instruction,

     this.model,

     this.enabled,

     this.rememberItems,

     this.retry,

     this.version,

     this.workflowMode,

     this.briefingTemplate,

     this.triggers,

     this.steps,

     this.queued,

     this.commandSeq,

     this.fireId,

     this.routineId,

     this.triggerId,

     this.scheduledAt,

     this.status,

     this.runId,

     this.deviceId,

     this.createdAt,

     this.briefingUrl,
  });

  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



  @JsonKey(
    
    name: r'name',
    required: false,
    includeIfNull: false,
  )


  final String? name;



  @JsonKey(
    
    name: r'instruction',
    required: false,
    includeIfNull: false,
  )


  final String? instruction;



  @JsonKey(
    
    name: r'model',
    required: false,
    includeIfNull: false,
  )


  final Object? model;



  @JsonKey(
    
    name: r'enabled',
    required: false,
    includeIfNull: false,
  )


  final bool? enabled;



  @JsonKey(
    
    name: r'remember_items',
    required: false,
    includeIfNull: false,
  )


  final bool? rememberItems;



  @JsonKey(
    
    name: r'retry',
    required: false,
    includeIfNull: false,
  )


  final String? retry;



  @JsonKey(
    
    name: r'version',
    required: false,
    includeIfNull: false,
  )


  final int? version;



      /// Execution mode ('single' prompt by default, or multi-step 'dag' workflow; CR-009 D-055).
  @JsonKey(
    
    name: r'workflow_mode',
    required: false,
    includeIfNull: false,
  )


  final RoutineWorkflowModeEnum? workflowMode;



      /// Optional consolidated briefing template used when workflow_mode is 'dag'.
  @JsonKey(
    
    name: r'briefing_template',
    required: false,
    includeIfNull: false,
  )


  final String? briefingTemplate;



      /// Triggers configured on this routine.
  @JsonKey(
    
    name: r'triggers',
    required: false,
    includeIfNull: false,
  )


  final List<RoutineTrigger>? triggers;



      /// Ordered DAG step definitions when workflow_mode is 'dag'.
  @JsonKey(
    
    name: r'steps',
    required: false,
    includeIfNull: false,
  )


  final List<RoutineStep>? steps;



      /// True when the mutation or fire was durably queued as a cloud-to-bot command because the bot is offline.
  @JsonKey(
    
    name: r'queued',
    required: false,
    includeIfNull: false,
  )


  final bool? queued;



      /// Monotonic per-device cloud-to-bot command sequence number assigned when enqueued.
  @JsonKey(
    
    name: r'command_seq',
    required: false,
    includeIfNull: false,
  )


  final int? commandSeq;



      /// Deterministic routine fire identifier (populated on manual fire and run-history items).
  @JsonKey(
    
    name: r'fire_id',
    required: false,
    includeIfNull: false,
  )


  final String? fireId;



      /// Parent routine ULID (populated on manual fire and run-history items).
  @JsonKey(
    
    name: r'routine_id',
    required: false,
    includeIfNull: false,
  )


  final String? routineId;



      /// Trigger ULID associated with a routine fire.
  @JsonKey(
    
    name: r'trigger_id',
    required: false,
    includeIfNull: false,
  )


  final String? triggerId;



      /// Scheduled UTC execution timestamp for a routine fire.
  @JsonKey(
    
    name: r'scheduled_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? scheduledAt;



      /// Lifecycle status of a routine run fire (`pending`, `dispatched`, `fired`, `queued`, `running`, `done`, `failed`, `cancelled`, `skipped`, `skipped_late`, `no_changes`, `coalesced`).
  @JsonKey(
    
    name: r'status',
    required: false,
    includeIfNull: false,
  )


  final String? status;



      /// Underlying agent run ULID when started.
  @JsonKey(
    
    name: r'run_id',
    required: false,
    includeIfNull: false,
  )


  final String? runId;



      /// Target or executing device ULID.
  @JsonKey(
    
    name: r'device_id',
    required: false,
    includeIfNull: false,
  )


  final String? deviceId;



      /// UTC timestamp when the routine run record was created.
  @JsonKey(
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;



      /// Consolidated briefing link for a DAG routine run, when produced.
  @JsonKey(
    
    name: r'briefing_url',
    required: false,
    includeIfNull: false,
  )


  final String? briefingUrl;





    @override
    bool operator ==(Object other) => identical(this, other) || other is Routine &&
      other.id == id &&
      other.botId == botId &&
      other.name == name &&
      other.instruction == instruction &&
      other.model == model &&
      other.enabled == enabled &&
      other.rememberItems == rememberItems &&
      other.retry == retry &&
      other.version == version &&
      other.workflowMode == workflowMode &&
      other.briefingTemplate == briefingTemplate &&
      other.triggers == triggers &&
      other.steps == steps &&
      other.queued == queued &&
      other.commandSeq == commandSeq &&
      other.fireId == fireId &&
      other.routineId == routineId &&
      other.triggerId == triggerId &&
      other.scheduledAt == scheduledAt &&
      other.status == status &&
      other.runId == runId &&
      other.deviceId == deviceId &&
      other.createdAt == createdAt &&
      other.briefingUrl == briefingUrl;

    @override
    int get hashCode =>
        id.hashCode +
        botId.hashCode +
        name.hashCode +
        instruction.hashCode +
        (model == null ? 0 : model.hashCode) +
        enabled.hashCode +
        rememberItems.hashCode +
        retry.hashCode +
        version.hashCode +
        workflowMode.hashCode +
        briefingTemplate.hashCode +
        triggers.hashCode +
        steps.hashCode +
        queued.hashCode +
        commandSeq.hashCode +
        fireId.hashCode +
        routineId.hashCode +
        triggerId.hashCode +
        scheduledAt.hashCode +
        status.hashCode +
        runId.hashCode +
        deviceId.hashCode +
        createdAt.hashCode +
        briefingUrl.hashCode;

  factory Routine.fromJson(Map<String, dynamic> json) => _$RoutineFromJson(json);

  Map<String, dynamic> toJson() => _$RoutineToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

/// Execution mode ('single' prompt by default, or multi-step 'dag' workflow; CR-009 D-055).
enum RoutineWorkflowModeEnum {
@JsonValue(r'single')
single(r'single'),
@JsonValue(r'dag')
dag(r'dag');

const RoutineWorkflowModeEnum(this.value);

final String value;

@override
String toString() => value;
}



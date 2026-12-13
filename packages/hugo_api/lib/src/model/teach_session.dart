//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/teach_draft.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'teach_session.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class TeachSession {
  /// Returns a new [TeachSession] instance.
  TeachSession({

     this.id,

     this.botId,

     this.goal,

     this.status,

     this.eventsRef,

     this.skillId,

     this.startedAt,

     this.stoppedAt,

     this.maxDurationSeconds,

     this.targetMode,

     this.startUrl,

     this.deviceId,

     this.commandId,

     this.queued,

     this.draft,
  });

      /// Canonical ULID of the teach session (`teach_recordings.id`).
  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



      /// Canonical ULID of the bot being taught.
  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



      /// Operator-provided goal statement describing the task being taught.
  @JsonKey(
    
    name: r'goal',
    required: false,
    includeIfNull: false,
  )


  final String? goal;



      /// Lifecycle state of the teach session (`recording`, `compiling`, `drafted`, `saved`, or `expired`).
  @JsonKey(
    
    name: r'status',
    required: false,
    includeIfNull: false,
  )


  final String? status;



      /// Content-addressed blob reference to the scrubbed recorded teach events, when stopped.
  @JsonKey(
    
    name: r'events_ref',
    required: false,
    includeIfNull: false,
  )


  final String? eventsRef;



      /// Canonical ULID of the saved skill once `saveTeachDraft` completes.
  @JsonKey(
    
    name: r'skill_id',
    required: false,
    includeIfNull: false,
  )


  final String? skillId;



      /// UTC timestamp when recording started.
  @JsonKey(
    
    name: r'started_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? startedAt;



      /// UTC timestamp when recording stopped or expired.
  @JsonKey(
    
    name: r'stopped_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? stoppedAt;



      /// Recording time cap in seconds (default and hard maximum 600s / 10 minutes per F6).
          // minimum: 1
          // maximum: 600
  @JsonKey(
    
    name: r'max_duration_seconds',
    required: false,
    includeIfNull: false,
  )


  final int? maxDurationSeconds;



      /// Recording capture target (`bot_browser` or `extension`).
  @JsonKey(
    
    name: r'target_mode',
    required: false,
    includeIfNull: false,
  )


  final String? targetMode;



      /// Optional initial HTTP/HTTPS URL for the recording session (credentials never permitted).
  @JsonKey(
    
    name: r'start_url',
    required: false,
    includeIfNull: false,
  )


  final String? startUrl;



      /// Target device ULID executing or receiving the teach session command, when resolved.
  @JsonKey(
    
    name: r'device_id',
    required: false,
    includeIfNull: false,
  )


  final String? deviceId;



      /// Durable cloud-to-bot command key (`<device_id>:<cseq>`) enqueued for asynchronous bot synchronization (for example `saveTeachDraft`).
  @JsonKey(
    
    name: r'command_id',
    required: false,
    includeIfNull: false,
  )


  final String? commandId;



      /// True when the cloud persisted the change and queued a bot-side command for delivery.
  @JsonKey(
    
    name: r'queued',
    required: false,
    includeIfNull: false,
  )


  final bool? queued;



  @JsonKey(
    
    name: r'draft',
    required: false,
    includeIfNull: false,
  )


  final TeachDraft? draft;





    @override
    bool operator ==(Object other) => identical(this, other) || other is TeachSession &&
      other.id == id &&
      other.botId == botId &&
      other.goal == goal &&
      other.status == status &&
      other.eventsRef == eventsRef &&
      other.skillId == skillId &&
      other.startedAt == startedAt &&
      other.stoppedAt == stoppedAt &&
      other.maxDurationSeconds == maxDurationSeconds &&
      other.targetMode == targetMode &&
      other.startUrl == startUrl &&
      other.deviceId == deviceId &&
      other.commandId == commandId &&
      other.queued == queued &&
      other.draft == draft;

    @override
    int get hashCode =>
        id.hashCode +
        botId.hashCode +
        goal.hashCode +
        status.hashCode +
        eventsRef.hashCode +
        skillId.hashCode +
        startedAt.hashCode +
        stoppedAt.hashCode +
        maxDurationSeconds.hashCode +
        targetMode.hashCode +
        startUrl.hashCode +
        deviceId.hashCode +
        commandId.hashCode +
        queued.hashCode +
        draft.hashCode;

  factory TeachSession.fromJson(Map<String, dynamic> json) => _$TeachSessionFromJson(json);

  Map<String, dynamic> toJson() => _$TeachSessionToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


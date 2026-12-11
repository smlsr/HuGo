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

     this.botId,

     this.conversationId,

     this.origin,

     this.parentRun,

     this.status,

     this.fence,

     this.usage,

     this.startedAt,

     this.endedAt,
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





    @override
    bool operator ==(Object other) => identical(this, other) || other is Run &&
      other.id == id &&
      other.botId == botId &&
      other.conversationId == conversationId &&
      other.origin == origin &&
      other.parentRun == parentRun &&
      other.status == status &&
      other.fence == fence &&
      other.usage == usage &&
      other.startedAt == startedAt &&
      other.endedAt == endedAt;

    @override
    int get hashCode =>
        id.hashCode +
        botId.hashCode +
        conversationId.hashCode +
        origin.hashCode +
        parentRun.hashCode +
        status.hashCode +
        fence.hashCode +
        (usage == null ? 0 : usage.hashCode) +
        startedAt.hashCode +
        endedAt.hashCode;

  factory Run.fromJson(Map<String, dynamic> json) => _$RunFromJson(json);

  Map<String, dynamic> toJson() => _$RunToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


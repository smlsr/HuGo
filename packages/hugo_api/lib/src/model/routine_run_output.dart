//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/reply_sentinel.dart';
import 'package:hugo_api/src/model/delivery_target.dart';
import 'package:hugo_api/src/model/attachment.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'routine_run_output.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class RoutineRunOutput {
  /// Returns a new [RoutineRunOutput] instance.
  RoutineRunOutput({

    required  this.routineId,

    required  this.fireId,

     this.runId,

    required  this.sentinel,

     this.summary,

     this.outputMessageId,

     this.deliveredTo,

     this.attachments,

     this.completedAt,
  });

  @JsonKey(
    
    name: r'routine_id',
    required: true,
    includeIfNull: false,
  )


  final String routineId;



      /// Routine fire identifier (32-char lowercase hex SHA-256 prefix).
  @JsonKey(
    
    name: r'fire_id',
    required: true,
    includeIfNull: false,
  )


  final String fireId;



  @JsonKey(
    
    name: r'run_id',
    required: false,
    includeIfNull: false,
  )


  final String? runId;



  @JsonKey(
    
    name: r'sentinel',
    required: true,
    includeIfNull: false,
  )


  final ReplySentinel sentinel;



  @JsonKey(
    
    name: r'summary',
    required: false,
    includeIfNull: false,
  )


  final String? summary;



  @JsonKey(
    
    name: r'output_message_id',
    required: false,
    includeIfNull: false,
  )


  final String? outputMessageId;



  @JsonKey(
    
    name: r'delivered_to',
    required: false,
    includeIfNull: false,
  )


  final List<DeliveryTarget>? deliveredTo;



  @JsonKey(
    
    name: r'attachments',
    required: false,
    includeIfNull: false,
  )


  final List<Attachment>? attachments;



  @JsonKey(
    
    name: r'completed_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? completedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is RoutineRunOutput &&
      other.routineId == routineId &&
      other.fireId == fireId &&
      other.runId == runId &&
      other.sentinel == sentinel &&
      other.summary == summary &&
      other.outputMessageId == outputMessageId &&
      other.deliveredTo == deliveredTo &&
      other.attachments == attachments &&
      other.completedAt == completedAt;

    @override
    int get hashCode =>
        routineId.hashCode +
        fireId.hashCode +
        runId.hashCode +
        sentinel.hashCode +
        summary.hashCode +
        outputMessageId.hashCode +
        deliveredTo.hashCode +
        attachments.hashCode +
        completedAt.hashCode;

  factory RoutineRunOutput.fromJson(Map<String, dynamic> json) => _$RoutineRunOutputFromJson(json);

  Map<String, dynamic> toJson() => _$RoutineRunOutputToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


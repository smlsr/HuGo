//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'approval.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class Approval {
  /// Returns a new [Approval] instance.
  Approval({

     this.id,

     this.runId,

     this.toolCallId,

     this.kind,

     this.summary,

     this.detail,

     this.status,

     this.answer,

     this.answeredBy,

     this.answeredAt,

     this.createdAt,
  });

  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



  @JsonKey(
    
    name: r'run_id',
    required: false,
    includeIfNull: false,
  )


  final String? runId;



  @JsonKey(
    
    name: r'tool_call_id',
    required: false,
    includeIfNull: false,
  )


  final String? toolCallId;



  @JsonKey(
    
    name: r'kind',
    required: false,
    includeIfNull: false,
  )


  final String? kind;



  @JsonKey(
    
    name: r'summary',
    required: false,
    includeIfNull: false,
  )


  final String? summary;



  @JsonKey(
    
    name: r'detail',
    required: false,
    includeIfNull: false,
  )


  final Object? detail;



  @JsonKey(
    
    name: r'status',
    required: false,
    includeIfNull: false,
  )


  final String? status;



  @JsonKey(
    
    name: r'answer',
    required: false,
    includeIfNull: false,
  )


  final String? answer;



  @JsonKey(
    
    name: r'answered_by',
    required: false,
    includeIfNull: false,
  )


  final String? answeredBy;



  @JsonKey(
    
    name: r'answered_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? answeredAt;



  @JsonKey(
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is Approval &&
      other.id == id &&
      other.runId == runId &&
      other.toolCallId == toolCallId &&
      other.kind == kind &&
      other.summary == summary &&
      other.detail == detail &&
      other.status == status &&
      other.answer == answer &&
      other.answeredBy == answeredBy &&
      other.answeredAt == answeredAt &&
      other.createdAt == createdAt;

    @override
    int get hashCode =>
        id.hashCode +
        runId.hashCode +
        toolCallId.hashCode +
        kind.hashCode +
        summary.hashCode +
        (detail == null ? 0 : detail.hashCode) +
        status.hashCode +
        answer.hashCode +
        answeredBy.hashCode +
        answeredAt.hashCode +
        createdAt.hashCode;

  factory Approval.fromJson(Map<String, dynamic> json) => _$ApprovalFromJson(json);

  Map<String, dynamic> toJson() => _$ApprovalToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


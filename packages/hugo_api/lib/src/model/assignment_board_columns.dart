//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/assignment.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'assignment_board_columns.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class AssignmentBoardColumns {
  /// Returns a new [AssignmentBoardColumns] instance.
  AssignmentBoardColumns({

    required  this.open,

    required  this.working,

    required  this.waiting,

    required  this.done,

    required  this.failed,

    required  this.cancelled,
  });

  @JsonKey(
    
    name: r'open',
    required: true,
    includeIfNull: false,
  )


  final List<Assignment> open;



  @JsonKey(
    
    name: r'working',
    required: true,
    includeIfNull: false,
  )


  final List<Assignment> working;



  @JsonKey(
    
    name: r'waiting',
    required: true,
    includeIfNull: false,
  )


  final List<Assignment> waiting;



  @JsonKey(
    
    name: r'done',
    required: true,
    includeIfNull: false,
  )


  final List<Assignment> done;



  @JsonKey(
    
    name: r'failed',
    required: true,
    includeIfNull: false,
  )


  final List<Assignment> failed;



  @JsonKey(
    
    name: r'cancelled',
    required: true,
    includeIfNull: false,
  )


  final List<Assignment> cancelled;





    @override
    bool operator ==(Object other) => identical(this, other) || other is AssignmentBoardColumns &&
      other.open == open &&
      other.working == working &&
      other.waiting == waiting &&
      other.done == done &&
      other.failed == failed &&
      other.cancelled == cancelled;

    @override
    int get hashCode =>
        open.hashCode +
        working.hashCode +
        waiting.hashCode +
        done.hashCode +
        failed.hashCode +
        cancelled.hashCode;

  factory AssignmentBoardColumns.fromJson(Map<String, dynamic> json) => _$AssignmentBoardColumnsFromJson(json);

  Map<String, dynamic> toJson() => _$AssignmentBoardColumnsToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


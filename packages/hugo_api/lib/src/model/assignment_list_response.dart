//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/assignment_board_columns.dart';
import 'package:hugo_api/src/model/assignment.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'assignment_list_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class AssignmentListResponse {
  /// Returns a new [AssignmentListResponse] instance.
  AssignmentListResponse({

    required  this.items,

    required  this.columns,

     this.nextCursor,
  });

  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<Assignment> items;



  @JsonKey(
    
    name: r'columns',
    required: true,
    includeIfNull: false,
  )


  final AssignmentBoardColumns columns;



  @JsonKey(
    
    name: r'next_cursor',
    required: false,
    includeIfNull: false,
  )


  final String? nextCursor;





    @override
    bool operator ==(Object other) => identical(this, other) || other is AssignmentListResponse &&
      other.items == items &&
      other.columns == columns &&
      other.nextCursor == nextCursor;

    @override
    int get hashCode =>
        items.hashCode +
        columns.hashCode +
        nextCursor.hashCode;

  factory AssignmentListResponse.fromJson(Map<String, dynamic> json) => _$AssignmentListResponseFromJson(json);

  Map<String, dynamic> toJson() => _$AssignmentListResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/computer_process.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'list_computer_processes200_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ListComputerProcesses200Response {
  /// Returns a new [ListComputerProcesses200Response] instance.
  ListComputerProcesses200Response({

    required  this.items,

     this.nextCursor,
  });

  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<ComputerProcess> items;



  @JsonKey(
    
    name: r'next_cursor',
    required: false,
    includeIfNull: false,
  )


  final String? nextCursor;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ListComputerProcesses200Response &&
      other.items == items &&
      other.nextCursor == nextCursor;

    @override
    int get hashCode =>
        items.hashCode +
        nextCursor.hashCode;

  factory ListComputerProcesses200Response.fromJson(Map<String, dynamic> json) => _$ListComputerProcesses200ResponseFromJson(json);

  Map<String, dynamic> toJson() => _$ListComputerProcesses200ResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/computer_file_entry.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'list_computer_files200_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ListComputerFiles200Response {
  /// Returns a new [ListComputerFiles200Response] instance.
  ListComputerFiles200Response({

    required  this.items,

     this.path,

     this.nextCursor,
  });

  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<ComputerFileEntry> items;



      /// Normalized directory path relative to `/home/hugo`.
  @JsonKey(
    
    name: r'path',
    required: false,
    includeIfNull: false,
  )


  final String? path;



  @JsonKey(
    
    name: r'next_cursor',
    required: false,
    includeIfNull: false,
  )


  final String? nextCursor;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ListComputerFiles200Response &&
      other.items == items &&
      other.path == path &&
      other.nextCursor == nextCursor;

    @override
    int get hashCode =>
        items.hashCode +
        path.hashCode +
        nextCursor.hashCode;

  factory ListComputerFiles200Response.fromJson(Map<String, dynamic> json) => _$ListComputerFiles200ResponseFromJson(json);

  Map<String, dynamic> toJson() => _$ListComputerFiles200ResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


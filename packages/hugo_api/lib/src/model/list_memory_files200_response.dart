//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/memory_file.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'list_memory_files200_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ListMemoryFiles200Response {
  /// Returns a new [ListMemoryFiles200Response] instance.
  ListMemoryFiles200Response({

    required  this.items,

     this.nextCursor,
  });

  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<MemoryFile> items;



  @JsonKey(
    
    name: r'next_cursor',
    required: false,
    includeIfNull: false,
  )


  final String? nextCursor;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ListMemoryFiles200Response &&
      other.items == items &&
      other.nextCursor == nextCursor;

    @override
    int get hashCode =>
        items.hashCode +
        nextCursor.hashCode;

  factory ListMemoryFiles200Response.fromJson(Map<String, dynamic> json) => _$ListMemoryFiles200ResponseFromJson(json);

  Map<String, dynamic> toJson() => _$ListMemoryFiles200ResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


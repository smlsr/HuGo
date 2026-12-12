//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/known_connector_directory_entry.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'list_known_directory200_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ListKnownDirectory200Response {
  /// Returns a new [ListKnownDirectory200Response] instance.
  ListKnownDirectory200Response({

    required  this.items,

     this.nextCursor,
  });

  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<KnownConnectorDirectoryEntry> items;



  @JsonKey(
    
    name: r'next_cursor',
    required: false,
    includeIfNull: false,
  )


  final String? nextCursor;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ListKnownDirectory200Response &&
      other.items == items &&
      other.nextCursor == nextCursor;

    @override
    int get hashCode =>
        items.hashCode +
        nextCursor.hashCode;

  factory ListKnownDirectory200Response.fromJson(Map<String, dynamic> json) => _$ListKnownDirectory200ResponseFromJson(json);

  Map<String, dynamic> toJson() => _$ListKnownDirectory200ResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


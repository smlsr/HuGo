//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/skill_file.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'list_skill_files200_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ListSkillFiles200Response {
  /// Returns a new [ListSkillFiles200Response] instance.
  ListSkillFiles200Response({

    required  this.items,

     this.revision,

     this.bundleDigest,

     this.nextCursor,
  });

  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<SkillFile> items;



  @JsonKey(
    
    name: r'revision',
    required: false,
    includeIfNull: false,
  )


  final int? revision;



  @JsonKey(
    
    name: r'bundle_digest',
    required: false,
    includeIfNull: false,
  )


  final String? bundleDigest;



  @JsonKey(
    
    name: r'next_cursor',
    required: false,
    includeIfNull: false,
  )


  final String? nextCursor;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ListSkillFiles200Response &&
      other.items == items &&
      other.revision == revision &&
      other.bundleDigest == bundleDigest &&
      other.nextCursor == nextCursor;

    @override
    int get hashCode =>
        items.hashCode +
        revision.hashCode +
        bundleDigest.hashCode +
        nextCursor.hashCode;

  factory ListSkillFiles200Response.fromJson(Map<String, dynamic> json) => _$ListSkillFiles200ResponseFromJson(json);

  Map<String, dynamic> toJson() => _$ListSkillFiles200ResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


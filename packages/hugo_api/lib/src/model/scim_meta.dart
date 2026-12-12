//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'scim_meta.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ScimMeta {
  /// Returns a new [ScimMeta] instance.
  ScimMeta({

    required  this.resourceType,

     this.created,

     this.lastModified,

     this.location,
  });

      /// SCIM resource type name (e.g. `User`).
  @JsonKey(
    
    name: r'resourceType',
    required: true,
    includeIfNull: false,
  )


  final String resourceType;



      /// UTC creation timestamp.
  @JsonKey(
    
    name: r'created',
    required: false,
    includeIfNull: false,
  )


  final DateTime? created;



      /// UTC last-modified timestamp.
  @JsonKey(
    
    name: r'lastModified',
    required: false,
    includeIfNull: false,
  )


  final DateTime? lastModified;



      /// Canonical SCIM resource location path.
  @JsonKey(
    
    name: r'location',
    required: false,
    includeIfNull: false,
  )


  final String? location;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ScimMeta &&
      other.resourceType == resourceType &&
      other.created == created &&
      other.lastModified == lastModified &&
      other.location == location;

    @override
    int get hashCode =>
        resourceType.hashCode +
        created.hashCode +
        lastModified.hashCode +
        location.hashCode;

  factory ScimMeta.fromJson(Map<String, dynamic> json) => _$ScimMetaFromJson(json);

  Map<String, dynamic> toJson() => _$ScimMetaToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


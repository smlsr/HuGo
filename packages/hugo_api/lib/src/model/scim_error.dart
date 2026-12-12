//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'scim_error.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ScimError {
  /// Returns a new [ScimError] instance.
  ScimError({

    required  this.schemas,

    required  this.status,

     this.scimType,

     this.detail,
  });

  @JsonKey(
    
    name: r'schemas',
    required: true,
    includeIfNull: false,
  )


  final List<String> schemas;



      /// HTTP status code serialized as a string per RFC 7644 §3.12.
  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final String status;



      /// Optional SCIM error keyword (`invalidFilter`, `invalidSyntax`, `invalidValue`, `uniqueness`, `noTarget`).
  @JsonKey(
    
    name: r'scimType',
    required: false,
    includeIfNull: false,
  )


  final String? scimType;



      /// Human-readable error detail without secrets or leaked tenant existence.
  @JsonKey(
    
    name: r'detail',
    required: false,
    includeIfNull: false,
  )


  final String? detail;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ScimError &&
      other.schemas == schemas &&
      other.status == status &&
      other.scimType == scimType &&
      other.detail == detail;

    @override
    int get hashCode =>
        schemas.hashCode +
        status.hashCode +
        scimType.hashCode +
        detail.hashCode;

  factory ScimError.fromJson(Map<String, dynamic> json) => _$ScimErrorFromJson(json);

  Map<String, dynamic> toJson() => _$ScimErrorToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


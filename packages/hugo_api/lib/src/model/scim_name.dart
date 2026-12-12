//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'scim_name.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ScimName {
  /// Returns a new [ScimName] instance.
  ScimName({

     this.formatted,

     this.givenName,

     this.familyName,
  });

  @JsonKey(
    
    name: r'formatted',
    required: false,
    includeIfNull: false,
  )


  final String? formatted;



  @JsonKey(
    
    name: r'givenName',
    required: false,
    includeIfNull: false,
  )


  final String? givenName;



  @JsonKey(
    
    name: r'familyName',
    required: false,
    includeIfNull: false,
  )


  final String? familyName;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ScimName &&
      other.formatted == formatted &&
      other.givenName == givenName &&
      other.familyName == familyName;

    @override
    int get hashCode =>
        formatted.hashCode +
        givenName.hashCode +
        familyName.hashCode;

  factory ScimName.fromJson(Map<String, dynamic> json) => _$ScimNameFromJson(json);

  Map<String, dynamic> toJson() => _$ScimNameToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


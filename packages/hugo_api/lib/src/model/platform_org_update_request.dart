//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_org_update_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformOrgUpdateRequest {
  /// Returns a new [PlatformOrgUpdateRequest] instance.
  PlatformOrgUpdateRequest({

     this.name,

     this.slug,

     this.planId,

     this.kind,
  });

  @JsonKey(
    
    name: r'name',
    required: false,
    includeIfNull: false,
  )


  final String? name;



  @JsonKey(
    
    name: r'slug',
    required: false,
    includeIfNull: false,
  )


  final String? slug;



  @JsonKey(
    
    name: r'plan_id',
    required: false,
    includeIfNull: false,
  )


  final String? planId;



  @JsonKey(
    
    name: r'kind',
    required: false,
    includeIfNull: false,
  )


  final PlatformOrgUpdateRequestKindEnum? kind;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformOrgUpdateRequest &&
      other.name == name &&
      other.slug == slug &&
      other.planId == planId &&
      other.kind == kind;

    @override
    int get hashCode =>
        name.hashCode +
        slug.hashCode +
        planId.hashCode +
        kind.hashCode;

  factory PlatformOrgUpdateRequest.fromJson(Map<String, dynamic> json) => _$PlatformOrgUpdateRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformOrgUpdateRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum PlatformOrgUpdateRequestKindEnum {
@JsonValue(r'org')
org(r'org'),
@JsonValue(r'personal')
personal(r'personal');

const PlatformOrgUpdateRequestKindEnum(this.value);

final String value;

@override
String toString() => value;
}



//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/platform_admin_record.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'list_platform_admins200_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ListPlatformAdmins200Response {
  /// Returns a new [ListPlatformAdmins200Response] instance.
  ListPlatformAdmins200Response({

     this.items,
  });

  @JsonKey(
    
    name: r'items',
    required: false,
    includeIfNull: false,
  )


  final List<PlatformAdminRecord>? items;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ListPlatformAdmins200Response &&
      other.items == items;

    @override
    int get hashCode =>
        items.hashCode;

  factory ListPlatformAdmins200Response.fromJson(Map<String, dynamic> json) => _$ListPlatformAdmins200ResponseFromJson(json);

  Map<String, dynamic> toJson() => _$ListPlatformAdmins200ResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


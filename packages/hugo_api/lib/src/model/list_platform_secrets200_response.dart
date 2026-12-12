//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/platform_secret_metadata.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'list_platform_secrets200_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ListPlatformSecrets200Response {
  /// Returns a new [ListPlatformSecrets200Response] instance.
  ListPlatformSecrets200Response({

     this.items,
  });

  @JsonKey(
    
    name: r'items',
    required: false,
    includeIfNull: false,
  )


  final List<PlatformSecretMetadata>? items;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ListPlatformSecrets200Response &&
      other.items == items;

    @override
    int get hashCode =>
        items.hashCode;

  factory ListPlatformSecrets200Response.fromJson(Map<String, dynamic> json) => _$ListPlatformSecrets200ResponseFromJson(json);

  Map<String, dynamic> toJson() => _$ListPlatformSecrets200ResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/platform_bifrost_provider.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'list_platform_bifrost_providers200_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ListPlatformBifrostProviders200Response {
  /// Returns a new [ListPlatformBifrostProviders200Response] instance.
  ListPlatformBifrostProviders200Response({

     this.items,
  });

  @JsonKey(
    
    name: r'items',
    required: false,
    includeIfNull: false,
  )


  final List<PlatformBifrostProvider>? items;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ListPlatformBifrostProviders200Response &&
      other.items == items;

    @override
    int get hashCode =>
        items.hashCode;

  factory ListPlatformBifrostProviders200Response.fromJson(Map<String, dynamic> json) => _$ListPlatformBifrostProviders200ResponseFromJson(json);

  Map<String, dynamic> toJson() => _$ListPlatformBifrostProviders200ResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


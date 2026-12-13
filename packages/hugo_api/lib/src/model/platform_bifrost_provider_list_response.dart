//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/platform_bifrost_provider.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_bifrost_provider_list_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformBifrostProviderListResponse {
  /// Returns a new [PlatformBifrostProviderListResponse] instance.
  PlatformBifrostProviderListResponse({

     this.items,
  });

  @JsonKey(
    
    name: r'items',
    required: false,
    includeIfNull: false,
  )


  final List<PlatformBifrostProvider>? items;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformBifrostProviderListResponse &&
      other.items == items;

    @override
    int get hashCode =>
        items.hashCode;

  factory PlatformBifrostProviderListResponse.fromJson(Map<String, dynamic> json) => _$PlatformBifrostProviderListResponseFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformBifrostProviderListResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


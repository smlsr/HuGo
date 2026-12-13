//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/public_auth_provider.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'public_auth_provider_list.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PublicAuthProviderList {
  /// Returns a new [PublicAuthProviderList] instance.
  PublicAuthProviderList({

    required  this.items,
  });

  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<PublicAuthProvider> items;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PublicAuthProviderList &&
      other.items == items;

    @override
    int get hashCode =>
        items.hashCode;

  factory PublicAuthProviderList.fromJson(Map<String, dynamic> json) => _$PublicAuthProviderListFromJson(json);

  Map<String, dynamic> toJson() => _$PublicAuthProviderListToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


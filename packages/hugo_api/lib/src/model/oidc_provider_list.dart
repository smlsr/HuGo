//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/oidc_provider.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'oidc_provider_list.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class OidcProviderList {
  /// Returns a new [OidcProviderList] instance.
  OidcProviderList({

    required  this.items,

     this.nextCursor,
  });

  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<OidcProvider> items;



      /// Opaque cursor token for fetching the next page; omitted on the final page.
  @JsonKey(
    
    name: r'next_cursor',
    required: false,
    includeIfNull: false,
  )


  final String? nextCursor;





    @override
    bool operator ==(Object other) => identical(this, other) || other is OidcProviderList &&
      other.items == items &&
      other.nextCursor == nextCursor;

    @override
    int get hashCode =>
        items.hashCode +
        nextCursor.hashCode;

  factory OidcProviderList.fromJson(Map<String, dynamic> json) => _$OidcProviderListFromJson(json);

  Map<String, dynamic> toJson() => _$OidcProviderListToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


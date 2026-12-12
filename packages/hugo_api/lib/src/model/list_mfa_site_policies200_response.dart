//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/mfa_site_policy.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'list_mfa_site_policies200_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ListMFASitePolicies200Response {
  /// Returns a new [ListMFASitePolicies200Response] instance.
  ListMFASitePolicies200Response({

    required  this.items,

     this.nextCursor,
  });

  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<MFASitePolicy> items;



  @JsonKey(
    
    name: r'next_cursor',
    required: false,
    includeIfNull: false,
  )


  final String? nextCursor;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ListMFASitePolicies200Response &&
      other.items == items &&
      other.nextCursor == nextCursor;

    @override
    int get hashCode =>
        items.hashCode +
        nextCursor.hashCode;

  factory ListMFASitePolicies200Response.fromJson(Map<String, dynamic> json) => _$ListMFASitePolicies200ResponseFromJson(json);

  Map<String, dynamic> toJson() => _$ListMFASitePolicies200ResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/integration_domain_policy.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'list_domain_policies200_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ListDomainPolicies200Response {
  /// Returns a new [ListDomainPolicies200Response] instance.
  ListDomainPolicies200Response({

    required  this.items,

     this.nextCursor,
  });

  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<IntegrationDomainPolicy> items;



  @JsonKey(
    
    name: r'next_cursor',
    required: false,
    includeIfNull: false,
  )


  final String? nextCursor;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ListDomainPolicies200Response &&
      other.items == items &&
      other.nextCursor == nextCursor;

    @override
    int get hashCode =>
        items.hashCode +
        nextCursor.hashCode;

  factory ListDomainPolicies200Response.fromJson(Map<String, dynamic> json) => _$ListDomainPolicies200ResponseFromJson(json);

  Map<String, dynamic> toJson() => _$ListDomainPolicies200ResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


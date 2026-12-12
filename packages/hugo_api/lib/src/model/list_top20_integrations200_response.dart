//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/integration_template.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'list_top20_integrations200_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ListTop20Integrations200Response {
  /// Returns a new [ListTop20Integrations200Response] instance.
  ListTop20Integrations200Response({

    required  this.items,
  });

  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<IntegrationTemplate> items;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ListTop20Integrations200Response &&
      other.items == items;

    @override
    int get hashCode =>
        items.hashCode;

  factory ListTop20Integrations200Response.fromJson(Map<String, dynamic> json) => _$ListTop20Integrations200ResponseFromJson(json);

  Map<String, dynamic> toJson() => _$ListTop20Integrations200ResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


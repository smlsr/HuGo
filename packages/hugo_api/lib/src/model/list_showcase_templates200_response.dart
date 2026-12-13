//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/showcase_template_summary.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'list_showcase_templates200_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ListShowcaseTemplates200Response {
  /// Returns a new [ListShowcaseTemplates200Response] instance.
  ListShowcaseTemplates200Response({

    required  this.items,
  });

  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<ShowcaseTemplateSummary> items;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ListShowcaseTemplates200Response &&
      other.items == items;

    @override
    int get hashCode =>
        items.hashCode;

  factory ListShowcaseTemplates200Response.fromJson(Map<String, dynamic> json) => _$ListShowcaseTemplates200ResponseFromJson(json);

  Map<String, dynamic> toJson() => _$ListShowcaseTemplates200ResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'showcase_plan_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ShowcasePlanRequest {
  /// Returns a new [ShowcasePlanRequest] instance.
  ShowcasePlanRequest({

     this.variables,
  });

      /// Typed overrides keyed by variable key.
  @JsonKey(
    
    name: r'variables',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? variables;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ShowcasePlanRequest &&
      other.variables == variables;

    @override
    int get hashCode =>
        variables.hashCode;

  factory ShowcasePlanRequest.fromJson(Map<String, dynamic> json) => _$ShowcasePlanRequestFromJson(json);

  Map<String, dynamic> toJson() => _$ShowcasePlanRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


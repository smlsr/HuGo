//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'put_plan_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PutPlanRequest {
  /// Returns a new [PutPlanRequest] instance.
  PutPlanRequest({

     this.name,

     this.entitlements,
  });

  @JsonKey(
    
    name: r'name',
    required: false,
    includeIfNull: false,
  )


  final String? name;



  @JsonKey(
    
    name: r'entitlements',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? entitlements;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PutPlanRequest &&
      other.name == name &&
      other.entitlements == entitlements;

    @override
    int get hashCode =>
        name.hashCode +
        entitlements.hashCode;

  factory PutPlanRequest.fromJson(Map<String, dynamic> json) => _$PutPlanRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PutPlanRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


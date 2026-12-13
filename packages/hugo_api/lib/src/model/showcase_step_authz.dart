//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'showcase_step_authz.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ShowcaseStepAuthz {
  /// Returns a new [ShowcaseStepAuthz] instance.
  ShowcaseStepAuthz({

    required  this.obj,

    required  this.act,
  });

  @JsonKey(
    
    name: r'obj',
    required: true,
    includeIfNull: false,
  )


  final String obj;



  @JsonKey(
    
    name: r'act',
    required: true,
    includeIfNull: false,
  )


  final String act;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ShowcaseStepAuthz &&
      other.obj == obj &&
      other.act == act;

    @override
    int get hashCode =>
        obj.hashCode +
        act.hashCode;

  factory ShowcaseStepAuthz.fromJson(Map<String, dynamic> json) => _$ShowcaseStepAuthzFromJson(json);

  Map<String, dynamic> toJson() => _$ShowcaseStepAuthzToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


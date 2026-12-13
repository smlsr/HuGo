//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'plan.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class Plan {
  /// Returns a new [Plan] instance.
  Plan({

    required  this.id,

    required  this.name,

    required  this.entitlements,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'name',
    required: true,
    includeIfNull: false,
  )


  final String name;



  @JsonKey(
    
    name: r'entitlements',
    required: true,
    includeIfNull: false,
  )


  final Map<String, Object?> entitlements;





    @override
    bool operator ==(Object other) => identical(this, other) || other is Plan &&
      other.id == id &&
      other.name == name &&
      other.entitlements == entitlements;

    @override
    int get hashCode =>
        id.hashCode +
        name.hashCode +
        entitlements.hashCode;

  factory Plan.fromJson(Map<String, dynamic> json) => _$PlanFromJson(json);

  Map<String, dynamic> toJson() => _$PlanToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'permission_pair.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PermissionPair {
  /// Returns a new [PermissionPair] instance.
  PermissionPair({

    required  this.obj,

    required  this.act,
  });

      /// Casbin object resource class (e.g. `bot`, `self`, `conversation`).
  @JsonKey(
    
    name: r'obj',
    required: true,
    includeIfNull: false,
  )


  final String obj;



      /// Casbin action verb (e.g. `read`, `write`, `admin`, `use`).
  @JsonKey(
    
    name: r'act',
    required: true,
    includeIfNull: false,
  )


  final String act;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PermissionPair &&
      other.obj == obj &&
      other.act == act;

    @override
    int get hashCode =>
        obj.hashCode +
        act.hashCode;

  factory PermissionPair.fromJson(Map<String, dynamic> json) => _$PermissionPairFromJson(json);

  Map<String, dynamic> toJson() => _$PermissionPairToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


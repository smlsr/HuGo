//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'team_permission_delete_result.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class TeamPermissionDeleteResult {
  /// Returns a new [TeamPermissionDeleteResult] instance.
  TeamPermissionDeleteResult({

    required  this.deleted,

    required  this.id,
  });

  @JsonKey(
    
    name: r'deleted',
    required: true,
    includeIfNull: false,
  )


  final bool deleted;



  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;





    @override
    bool operator ==(Object other) => identical(this, other) || other is TeamPermissionDeleteResult &&
      other.deleted == deleted &&
      other.id == id;

    @override
    int get hashCode =>
        deleted.hashCode +
        id.hashCode;

  factory TeamPermissionDeleteResult.fromJson(Map<String, dynamic> json) => _$TeamPermissionDeleteResultFromJson(json);

  Map<String, dynamic> toJson() => _$TeamPermissionDeleteResultToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


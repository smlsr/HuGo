//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/scim_patch_operation.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'scim_patch_op.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ScimPatchOp {
  /// Returns a new [ScimPatchOp] instance.
  ScimPatchOp({

     this.schemas,

     this.operations,
  });

  @JsonKey(
    
    name: r'schemas',
    required: false,
    includeIfNull: false,
  )


  final List<String>? schemas;



  @JsonKey(
    
    name: r'Operations',
    required: false,
    includeIfNull: false,
  )


  final List<ScimPatchOperation>? operations;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ScimPatchOp &&
      other.schemas == schemas &&
      other.operations == operations;

    @override
    int get hashCode =>
        schemas.hashCode +
        operations.hashCode;

  factory ScimPatchOp.fromJson(Map<String, dynamic> json) => _$ScimPatchOpFromJson(json);

  Map<String, dynamic> toJson() => _$ScimPatchOpToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'scim_patch_operation.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ScimPatchOperation {
  /// Returns a new [ScimPatchOperation] instance.
  ScimPatchOperation({

     this.op,

     this.path,

     this.value,
  });

      /// Operation verb (`add`, `replace`, or `remove`, case-insensitive).
  @JsonKey(
    
    name: r'op',
    required: false,
    includeIfNull: false,
  )


  final String? op;



      /// Optional SCIM attribute path expression.
  @JsonKey(
    
    name: r'path',
    required: false,
    includeIfNull: false,
  )


  final String? path;



      /// Operation value (boolean, string, object, or array depending on `op` and `path`).
  @JsonKey(
    
    name: r'value',
    required: false,
    includeIfNull: false,
  )


  final Object? value;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ScimPatchOperation &&
      other.op == op &&
      other.path == path &&
      other.value == value;

    @override
    int get hashCode =>
        op.hashCode +
        path.hashCode +
        (value == null ? 0 : value.hashCode);

  factory ScimPatchOperation.fromJson(Map<String, dynamic> json) => _$ScimPatchOperationFromJson(json);

  Map<String, dynamic> toJson() => _$ScimPatchOperationToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


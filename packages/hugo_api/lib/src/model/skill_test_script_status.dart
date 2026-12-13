//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'skill_test_script_status.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class SkillTestScriptStatus {
  /// Returns a new [SkillTestScriptStatus] instance.
  SkillTestScriptStatus({

     this.path,

     this.sha256,

     this.approved,

     this.runtime,
  });

  @JsonKey(
    
    name: r'path',
    required: false,
    includeIfNull: false,
  )


  final String? path;



  @JsonKey(
    
    name: r'sha256',
    required: false,
    includeIfNull: false,
  )


  final String? sha256;



  @JsonKey(
    
    name: r'approved',
    required: false,
    includeIfNull: false,
  )


  final bool? approved;



  @JsonKey(
    
    name: r'runtime',
    required: false,
    includeIfNull: false,
  )


  final String? runtime;





    @override
    bool operator ==(Object other) => identical(this, other) || other is SkillTestScriptStatus &&
      other.path == path &&
      other.sha256 == sha256 &&
      other.approved == approved &&
      other.runtime == runtime;

    @override
    int get hashCode =>
        path.hashCode +
        sha256.hashCode +
        approved.hashCode +
        runtime.hashCode;

  factory SkillTestScriptStatus.fromJson(Map<String, dynamic> json) => _$SkillTestScriptStatusFromJson(json);

  Map<String, dynamic> toJson() => _$SkillTestScriptStatusToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


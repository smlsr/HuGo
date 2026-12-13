//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'skill_test_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class SkillTestRequest {
  /// Returns a new [SkillTestRequest] instance.
  SkillTestRequest({

     this.mode,

     this.deviceId,

     this.botId,

     this.scriptPath,

     this.inputs,
  });

  @JsonKey(
    
    name: r'mode',
    required: false,
    includeIfNull: false,
  )


  final String? mode;



  @JsonKey(
    
    name: r'device_id',
    required: false,
    includeIfNull: false,
  )


  final String? deviceId;



  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



  @JsonKey(
    
    name: r'script_path',
    required: false,
    includeIfNull: false,
  )


  final String? scriptPath;



  @JsonKey(
    
    name: r'inputs',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? inputs;





    @override
    bool operator ==(Object other) => identical(this, other) || other is SkillTestRequest &&
      other.mode == mode &&
      other.deviceId == deviceId &&
      other.botId == botId &&
      other.scriptPath == scriptPath &&
      other.inputs == inputs;

    @override
    int get hashCode =>
        mode.hashCode +
        deviceId.hashCode +
        botId.hashCode +
        scriptPath.hashCode +
        inputs.hashCode;

  factory SkillTestRequest.fromJson(Map<String, dynamic> json) => _$SkillTestRequestFromJson(json);

  Map<String, dynamic> toJson() => _$SkillTestRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


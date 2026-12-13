//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/platform_otel_validation_error.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_config_validation_result.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformConfigValidationResult {
  /// Returns a new [PlatformConfigValidationResult] instance.
  PlatformConfigValidationResult({

     this.ok,

     this.messages,

     this.errors,

     this.digest,

     this.exporterMode,

     this.projectId,
  });

  @JsonKey(
    
    name: r'ok',
    required: false,
    includeIfNull: false,
  )


  final bool? ok;



  @JsonKey(
    
    name: r'messages',
    required: false,
    includeIfNull: false,
  )


  final List<String>? messages;



  @JsonKey(
    
    name: r'errors',
    required: false,
    includeIfNull: false,
  )


  final List<PlatformOtelValidationError>? errors;



  @JsonKey(
    
    name: r'digest',
    required: false,
    includeIfNull: false,
  )


  final String? digest;



  @JsonKey(
    
    name: r'exporter_mode',
    required: false,
    includeIfNull: false,
  )


  final String? exporterMode;



  @JsonKey(
    
    name: r'project_id',
    required: false,
    includeIfNull: false,
  )


  final String? projectId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformConfigValidationResult &&
      other.ok == ok &&
      other.messages == messages &&
      other.errors == errors &&
      other.digest == digest &&
      other.exporterMode == exporterMode &&
      other.projectId == projectId;

    @override
    int get hashCode =>
        ok.hashCode +
        messages.hashCode +
        errors.hashCode +
        digest.hashCode +
        exporterMode.hashCode +
        projectId.hashCode;

  factory PlatformConfigValidationResult.fromJson(Map<String, dynamic> json) => _$PlatformConfigValidationResultFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformConfigValidationResultToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


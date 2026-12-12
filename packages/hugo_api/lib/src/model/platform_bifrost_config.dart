//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_bifrost_config.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformBifrostConfig {
  /// Returns a new [PlatformBifrostConfig] instance.
  PlatformBifrostConfig({

     this.revision,

     this.configText,

     this.googleBackendMode,

     this.defaultVertexProjectId,

     this.defaultVertexRegion,
  });

  @JsonKey(
    
    name: r'revision',
    required: false,
    includeIfNull: false,
  )


  final String? revision;



  @JsonKey(
    
    name: r'config_text',
    required: false,
    includeIfNull: false,
  )


  final String? configText;



  @JsonKey(
    
    name: r'google_backend_mode',
    required: false,
    includeIfNull: false,
  )


  final String? googleBackendMode;



  @JsonKey(
    
    name: r'default_vertex_project_id',
    required: false,
    includeIfNull: false,
  )


  final String? defaultVertexProjectId;



  @JsonKey(
    
    name: r'default_vertex_region',
    required: false,
    includeIfNull: false,
  )


  final String? defaultVertexRegion;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformBifrostConfig &&
      other.revision == revision &&
      other.configText == configText &&
      other.googleBackendMode == googleBackendMode &&
      other.defaultVertexProjectId == defaultVertexProjectId &&
      other.defaultVertexRegion == defaultVertexRegion;

    @override
    int get hashCode =>
        revision.hashCode +
        configText.hashCode +
        googleBackendMode.hashCode +
        defaultVertexProjectId.hashCode +
        defaultVertexRegion.hashCode;

  factory PlatformBifrostConfig.fromJson(Map<String, dynamic> json) => _$PlatformBifrostConfigFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformBifrostConfigToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


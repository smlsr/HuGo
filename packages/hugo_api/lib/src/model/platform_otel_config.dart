//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_otel_config.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformOtelConfig {
  /// Returns a new [PlatformOtelConfig] instance.
  PlatformOtelConfig({

     this.revision,

     this.configText,

     this.exporterMode,

     this.projectId,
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
    bool operator ==(Object other) => identical(this, other) || other is PlatformOtelConfig &&
      other.revision == revision &&
      other.configText == configText &&
      other.exporterMode == exporterMode &&
      other.projectId == projectId;

    @override
    int get hashCode =>
        revision.hashCode +
        configText.hashCode +
        exporterMode.hashCode +
        projectId.hashCode;

  factory PlatformOtelConfig.fromJson(Map<String, dynamic> json) => _$PlatformOtelConfigFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformOtelConfigToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


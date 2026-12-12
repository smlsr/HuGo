//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_otel_status.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformOtelStatus {
  /// Returns a new [PlatformOtelStatus] instance.
  PlatformOtelStatus({

     this.service,

     this.health,

     this.exporterMode,

     this.projectId,

     this.reloadMode,
  });

  @JsonKey(
    
    name: r'service',
    required: false,
    includeIfNull: false,
  )


  final String? service;



  @JsonKey(
    
    name: r'health',
    required: false,
    includeIfNull: false,
  )


  final String? health;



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



  @JsonKey(
    
    name: r'reload_mode',
    required: false,
    includeIfNull: false,
  )


  final String? reloadMode;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformOtelStatus &&
      other.service == service &&
      other.health == health &&
      other.exporterMode == exporterMode &&
      other.projectId == projectId &&
      other.reloadMode == reloadMode;

    @override
    int get hashCode =>
        service.hashCode +
        health.hashCode +
        exporterMode.hashCode +
        projectId.hashCode +
        reloadMode.hashCode;

  factory PlatformOtelStatus.fromJson(Map<String, dynamic> json) => _$PlatformOtelStatusFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformOtelStatusToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


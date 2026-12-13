//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/platform_otel_revision_summary.dart';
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

     this.revisionNumber,

     this.digest,

     this.status,

     this.reloadMode,

     this.summary,

     this.reason,

     this.updatedBy,

     this.updatedAt,

     this.appliedAt,

     this.auditId,

     this.revisions,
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



  @JsonKey(
    
    name: r'revision_number',
    required: false,
    includeIfNull: false,
  )


  final int? revisionNumber;



  @JsonKey(
    
    name: r'digest',
    required: false,
    includeIfNull: false,
  )


  final String? digest;



  @JsonKey(
    
    name: r'status',
    required: false,
    includeIfNull: false,
  )


  final String? status;



  @JsonKey(
    
    name: r'reload_mode',
    required: false,
    includeIfNull: false,
  )


  final String? reloadMode;



  @JsonKey(
    
    name: r'summary',
    required: false,
    includeIfNull: false,
  )


  final String? summary;



  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;



  @JsonKey(
    
    name: r'updated_by',
    required: false,
    includeIfNull: false,
  )


  final String? updatedBy;



  @JsonKey(
    
    name: r'updated_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? updatedAt;



  @JsonKey(
    
    name: r'applied_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? appliedAt;



  @JsonKey(
    
    name: r'audit_id',
    required: false,
    includeIfNull: false,
  )


  final String? auditId;



  @JsonKey(
    
    name: r'revisions',
    required: false,
    includeIfNull: false,
  )


  final List<PlatformOtelRevisionSummary>? revisions;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformOtelConfig &&
      other.revision == revision &&
      other.configText == configText &&
      other.exporterMode == exporterMode &&
      other.projectId == projectId &&
      other.revisionNumber == revisionNumber &&
      other.digest == digest &&
      other.status == status &&
      other.reloadMode == reloadMode &&
      other.summary == summary &&
      other.reason == reason &&
      other.updatedBy == updatedBy &&
      other.updatedAt == updatedAt &&
      other.appliedAt == appliedAt &&
      other.auditId == auditId &&
      other.revisions == revisions;

    @override
    int get hashCode =>
        revision.hashCode +
        configText.hashCode +
        exporterMode.hashCode +
        projectId.hashCode +
        revisionNumber.hashCode +
        digest.hashCode +
        status.hashCode +
        reloadMode.hashCode +
        summary.hashCode +
        reason.hashCode +
        updatedBy.hashCode +
        updatedAt.hashCode +
        appliedAt.hashCode +
        auditId.hashCode +
        revisions.hashCode;

  factory PlatformOtelConfig.fromJson(Map<String, dynamic> json) => _$PlatformOtelConfigFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformOtelConfigToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


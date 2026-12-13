//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_otel_revision_summary.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformOtelRevisionSummary {
  /// Returns a new [PlatformOtelRevisionSummary] instance.
  PlatformOtelRevisionSummary({

     this.id,

     this.revision,

     this.revisionNumber,

     this.digest,

     this.status,

     this.exporterMode,

     this.projectId,

     this.summary,

     this.createdBy,

     this.createdAt,

     this.appliedAt,
  });

  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



      /// Revision identifier (e.g. otel-r1).
  @JsonKey(
    
    name: r'revision',
    required: false,
    includeIfNull: false,
  )


  final String? revision;



  @JsonKey(
    
    name: r'revision_number',
    required: false,
    includeIfNull: false,
  )


  final int? revisionNumber;



      /// SHA-256 digest of the collector configuration text.
  @JsonKey(
    
    name: r'digest',
    required: false,
    includeIfNull: false,
  )


  final String? digest;



      /// Revision status (`draft`, `validated`, `active`, `rolled_back`, `failed`).
  @JsonKey(
    
    name: r'status',
    required: false,
    includeIfNull: false,
  )


  final String? status;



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
    
    name: r'summary',
    required: false,
    includeIfNull: false,
  )


  final String? summary;



  @JsonKey(
    
    name: r'created_by',
    required: false,
    includeIfNull: false,
  )


  final String? createdBy;



  @JsonKey(
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;



  @JsonKey(
    
    name: r'applied_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? appliedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformOtelRevisionSummary &&
      other.id == id &&
      other.revision == revision &&
      other.revisionNumber == revisionNumber &&
      other.digest == digest &&
      other.status == status &&
      other.exporterMode == exporterMode &&
      other.projectId == projectId &&
      other.summary == summary &&
      other.createdBy == createdBy &&
      other.createdAt == createdAt &&
      other.appliedAt == appliedAt;

    @override
    int get hashCode =>
        id.hashCode +
        revision.hashCode +
        revisionNumber.hashCode +
        digest.hashCode +
        status.hashCode +
        exporterMode.hashCode +
        projectId.hashCode +
        summary.hashCode +
        createdBy.hashCode +
        createdAt.hashCode +
        appliedAt.hashCode;

  factory PlatformOtelRevisionSummary.fromJson(Map<String, dynamic> json) => _$PlatformOtelRevisionSummaryFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformOtelRevisionSummaryToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


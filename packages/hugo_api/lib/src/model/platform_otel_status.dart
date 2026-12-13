//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/platform_otel_revision_summary.dart';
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

     this.activeRevision,

     this.revisionNumber,

     this.configDigest,

     this.lastAction,

     this.lastActionMode,

     this.lastActionOutcome,

     this.lastActionAt,

     this.healthCheckedAt,

     this.restartCount,

     this.rolledBack,

     this.rollbackRevision,

     this.auditId,

     this.error,

     this.revisions,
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



  @JsonKey(
    
    name: r'active_revision',
    required: false,
    includeIfNull: false,
  )


  final String? activeRevision;



  @JsonKey(
    
    name: r'revision_number',
    required: false,
    includeIfNull: false,
  )


  final int? revisionNumber;



  @JsonKey(
    
    name: r'config_digest',
    required: false,
    includeIfNull: false,
  )


  final String? configDigest;



  @JsonKey(
    
    name: r'last_action',
    required: false,
    includeIfNull: false,
  )


  final String? lastAction;



  @JsonKey(
    
    name: r'last_action_mode',
    required: false,
    includeIfNull: false,
  )


  final String? lastActionMode;



  @JsonKey(
    
    name: r'last_action_outcome',
    required: false,
    includeIfNull: false,
  )


  final String? lastActionOutcome;



  @JsonKey(
    
    name: r'last_action_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? lastActionAt;



  @JsonKey(
    
    name: r'health_checked_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? healthCheckedAt;



  @JsonKey(
    
    name: r'restart_count',
    required: false,
    includeIfNull: false,
  )


  final int? restartCount;



  @JsonKey(
    
    name: r'rolled_back',
    required: false,
    includeIfNull: false,
  )


  final bool? rolledBack;



  @JsonKey(
    
    name: r'rollback_revision',
    required: false,
    includeIfNull: false,
  )


  final String? rollbackRevision;



  @JsonKey(
    
    name: r'audit_id',
    required: false,
    includeIfNull: false,
  )


  final String? auditId;



  @JsonKey(
    
    name: r'error',
    required: false,
    includeIfNull: false,
  )


  final String? error;



  @JsonKey(
    
    name: r'revisions',
    required: false,
    includeIfNull: false,
  )


  final List<PlatformOtelRevisionSummary>? revisions;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformOtelStatus &&
      other.service == service &&
      other.health == health &&
      other.exporterMode == exporterMode &&
      other.projectId == projectId &&
      other.reloadMode == reloadMode &&
      other.activeRevision == activeRevision &&
      other.revisionNumber == revisionNumber &&
      other.configDigest == configDigest &&
      other.lastAction == lastAction &&
      other.lastActionMode == lastActionMode &&
      other.lastActionOutcome == lastActionOutcome &&
      other.lastActionAt == lastActionAt &&
      other.healthCheckedAt == healthCheckedAt &&
      other.restartCount == restartCount &&
      other.rolledBack == rolledBack &&
      other.rollbackRevision == rollbackRevision &&
      other.auditId == auditId &&
      other.error == error &&
      other.revisions == revisions;

    @override
    int get hashCode =>
        service.hashCode +
        health.hashCode +
        exporterMode.hashCode +
        projectId.hashCode +
        reloadMode.hashCode +
        activeRevision.hashCode +
        revisionNumber.hashCode +
        configDigest.hashCode +
        lastAction.hashCode +
        lastActionMode.hashCode +
        lastActionOutcome.hashCode +
        lastActionAt.hashCode +
        healthCheckedAt.hashCode +
        restartCount.hashCode +
        rolledBack.hashCode +
        rollbackRevision.hashCode +
        auditId.hashCode +
        error.hashCode +
        revisions.hashCode;

  factory PlatformOtelStatus.fromJson(Map<String, dynamic> json) => _$PlatformOtelStatusFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformOtelStatusToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


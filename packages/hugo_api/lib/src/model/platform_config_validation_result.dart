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

     this.revision,

     this.providerId,

     this.googleBackendMode,

     this.health,

     this.latencyMs,

     this.checkedAt,

     this.auditId,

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



      /// Optional candidate or active config revision identifier.
  @JsonKey(
    
    name: r'revision',
    required: false,
    includeIfNull: false,
  )


  final String? revision;



      /// Optional provider pool identifier when returned from a connectivity probe.
  @JsonKey(
    
    name: r'provider_id',
    required: false,
    includeIfNull: false,
  )


  final String? providerId;



      /// Active or candidate Gemini backend mode (`google_vertex` or `google_ai_studio`).
  @JsonKey(
    
    name: r'google_backend_mode',
    required: false,
    includeIfNull: false,
  )


  final String? googleBackendMode;



      /// Resulting probe or readiness state (`ok`, `degraded`, `error`, `revoked`).
  @JsonKey(
    
    name: r'health',
    required: false,
    includeIfNull: false,
  )


  final String? health;



      /// Optional probe latency in milliseconds.
  @JsonKey(
    
    name: r'latency_ms',
    required: false,
    includeIfNull: false,
  )


  final int? latencyMs;



      /// UTC timestamp of validation or probe execution.
  @JsonKey(
    
    name: r'checked_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? checkedAt;



      /// Optional immutable platform admin audit row identifier.
  @JsonKey(
    
    name: r'audit_id',
    required: false,
    includeIfNull: false,
  )


  final String? auditId;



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
      other.revision == revision &&
      other.providerId == providerId &&
      other.googleBackendMode == googleBackendMode &&
      other.health == health &&
      other.latencyMs == latencyMs &&
      other.checkedAt == checkedAt &&
      other.auditId == auditId &&
      other.errors == errors &&
      other.digest == digest &&
      other.exporterMode == exporterMode &&
      other.projectId == projectId;

    @override
    int get hashCode =>
        ok.hashCode +
        messages.hashCode +
        revision.hashCode +
        providerId.hashCode +
        googleBackendMode.hashCode +
        health.hashCode +
        latencyMs.hashCode +
        checkedAt.hashCode +
        auditId.hashCode +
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


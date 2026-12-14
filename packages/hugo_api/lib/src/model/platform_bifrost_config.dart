//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/platform_bifrost_routing_policy.dart';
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

     this.plane,

     this.credentialSource,

     this.reloadMode,

     this.vertexRegions,

     this.routing,

     this.secretRevisions,

     this.enabledModels,

     this.reason,

     this.updatedBy,

     this.updatedAt,

     this.auditId,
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



      /// Explicit Gemini backend mode (`google_vertex` or `google_ai_studio`).
  @JsonKey(
    
    name: r'google_backend_mode',
    required: false,
    includeIfNull: false,
  )


  final String? googleBackendMode;



      /// Default Google Cloud project ID for `google_vertex` mode (default `hugo-517401`).
  @JsonKey(
    
    name: r'default_vertex_project_id',
    required: false,
    includeIfNull: false,
  )


  final String? defaultVertexProjectId;



      /// Default Google Cloud region for `google_vertex` mode (default `us-central1`).
  @JsonKey(
    
    name: r'default_vertex_region',
    required: false,
    includeIfNull: false,
  )


  final String? defaultVertexRegion;



      /// Optional plane guard; if provided must be `platform_managed`.
  @JsonKey(
    
    name: r'plane',
    required: false,
    includeIfNull: false,
  )


  final String? plane;



      /// Optional credential source guard; if provided must be `platform_managed` (never `tenant_byok`).
  @JsonKey(
    
    name: r'credential_source',
    required: false,
    includeIfNull: false,
  )


  final String? credentialSource;



      /// Config apply strategy (`reload_or_restart`, `reload_only`, `supervised_restart`).
  @JsonKey(
    
    name: r'reload_mode',
    required: false,
    includeIfNull: false,
  )


  final String? reloadMode;



  @JsonKey(
    
    name: r'vertex_regions',
    required: false,
    includeIfNull: false,
  )


  final List<String>? vertexRegions;



  @JsonKey(
    
    name: r'routing',
    required: false,
    includeIfNull: false,
  )


  final PlatformBifrostRoutingPolicy? routing;



      /// Metadata-only snapshot of active platform-managed provider secret versions.
  @JsonKey(
    
    name: r'secret_revisions',
    required: false,
    includeIfNull: false,
  )


  final Map<String, String>? secretRevisions;



      /// Explicit list of upstream catalog model IDs enabled on the Cloud Bifrost Router for HuGo Cloud Inference (`CR-034`).
  @JsonKey(
    
    name: r'enabled_models',
    required: false,
    includeIfNull: false,
  )


  final List<String>? enabledModels;



      /// Operator audit reason recorded before mutating Bifrost config.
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



      /// Immutable platform admin audit row identifier for this revision.
  @JsonKey(
    
    name: r'audit_id',
    required: false,
    includeIfNull: false,
  )


  final String? auditId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformBifrostConfig &&
      other.revision == revision &&
      other.configText == configText &&
      other.googleBackendMode == googleBackendMode &&
      other.defaultVertexProjectId == defaultVertexProjectId &&
      other.defaultVertexRegion == defaultVertexRegion &&
      other.plane == plane &&
      other.credentialSource == credentialSource &&
      other.reloadMode == reloadMode &&
      other.vertexRegions == vertexRegions &&
      other.routing == routing &&
      other.secretRevisions == secretRevisions &&
      other.enabledModels == enabledModels &&
      other.reason == reason &&
      other.updatedBy == updatedBy &&
      other.updatedAt == updatedAt &&
      other.auditId == auditId;

    @override
    int get hashCode =>
        revision.hashCode +
        configText.hashCode +
        googleBackendMode.hashCode +
        defaultVertexProjectId.hashCode +
        defaultVertexRegion.hashCode +
        plane.hashCode +
        credentialSource.hashCode +
        reloadMode.hashCode +
        vertexRegions.hashCode +
        routing.hashCode +
        secretRevisions.hashCode +
        enabledModels.hashCode +
        reason.hashCode +
        updatedBy.hashCode +
        updatedAt.hashCode +
        auditId.hashCode;

  factory PlatformBifrostConfig.fromJson(Map<String, dynamic> json) => _$PlatformBifrostConfigFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformBifrostConfigToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


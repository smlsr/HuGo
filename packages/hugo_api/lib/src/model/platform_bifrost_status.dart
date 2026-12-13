//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/platform_bifrost_routing_policy.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_bifrost_status.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformBifrostStatus {
  /// Returns a new [PlatformBifrostStatus] instance.
  PlatformBifrostStatus({

     this.service,

     this.health,

     this.activeProviderPools,

     this.googleBackendMode,

     this.reloadMode,

     this.revision,

     this.plane,

     this.credentialSource,

     this.vertexProjectId,

     this.vertexRegion,

     this.vertexRegions,

     this.vertexApiEnabled,

     this.vertexIamReady,

     this.routing,

     this.secretRevisions,

     this.lastAction,

     this.lastActionOutcome,

     this.healthzVerified,

     this.healthzStatusCode,

     this.healthzCheckedAt,

     this.updatedAt,

     this.auditId,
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
    
    name: r'active_provider_pools',
    required: false,
    includeIfNull: false,
  )


  final List<String>? activeProviderPools;



      /// Explicit Gemini backend mode (`google_vertex` or `google_ai_studio`).
  @JsonKey(
    
    name: r'google_backend_mode',
    required: false,
    includeIfNull: false,
  )


  final String? googleBackendMode;



      /// Active reload/restart strategy (`reload_or_restart`, `reload_only`, `supervised_restart`).
  @JsonKey(
    
    name: r'reload_mode',
    required: false,
    includeIfNull: false,
  )


  final String? reloadMode;



      /// Active persisted Bifrost configuration revision identifier (e.g. `bf-r1`).
  @JsonKey(
    
    name: r'revision',
    required: false,
    includeIfNull: false,
  )


  final String? revision;



      /// Control plane owner; always `platform_managed`.
  @JsonKey(
    
    name: r'plane',
    required: false,
    includeIfNull: false,
  )


  final String? plane;



      /// Upstream credential attribution for platform-managed inference; always `platform_managed`.
  @JsonKey(
    
    name: r'credential_source',
    required: false,
    includeIfNull: false,
  )


  final String? credentialSource;



      /// Active Google Cloud Vertex AI project identifier (default `hugo-517401`).
  @JsonKey(
    
    name: r'vertex_project_id',
    required: false,
    includeIfNull: false,
  )


  final String? vertexProjectId;



      /// Primary Google Cloud Vertex AI region (default `us-central1`).
  @JsonKey(
    
    name: r'vertex_region',
    required: false,
    includeIfNull: false,
  )


  final String? vertexRegion;



      /// Configured Vertex AI discovery/routing regions.
  @JsonKey(
    
    name: r'vertex_regions',
    required: false,
    includeIfNull: false,
  )


  final List<String>? vertexRegions;



      /// Whether `aiplatform.googleapis.com` enablement check succeeded for `vertex_project_id`.
  @JsonKey(
    
    name: r'vertex_api_enabled',
    required: false,
    includeIfNull: false,
  )


  final bool? vertexApiEnabled;



      /// Whether Vertex AI ADC / Workload Identity IAM readiness check succeeded.
  @JsonKey(
    
    name: r'vertex_iam_ready',
    required: false,
    includeIfNull: false,
  )


  final bool? vertexIamReady;



  @JsonKey(
    
    name: r'routing',
    required: false,
    includeIfNull: false,
  )


  final PlatformBifrostRoutingPolicy? routing;



      /// Map of provider pool ID to active platform-managed secret version/revision (metadata only; never plaintext).
  @JsonKey(
    
    name: r'secret_revisions',
    required: false,
    includeIfNull: false,
  )


  final Map<String, String>? secretRevisions;



      /// Most recent lifecycle operation (`status`, `config_update`, `reload`, `supervised_restart`).
  @JsonKey(
    
    name: r'last_action',
    required: false,
    includeIfNull: false,
  )


  final String? lastAction;



      /// Outcome of the most recent lifecycle operation (`ok`, `fallback_restart_ok`, `failed`).
  @JsonKey(
    
    name: r'last_action_outcome',
    required: false,
    includeIfNull: false,
  )


  final String? lastActionOutcome;



      /// True only when post-action `/healthz` verification returned healthy.
  @JsonKey(
    
    name: r'healthz_verified',
    required: false,
    includeIfNull: false,
  )


  final bool? healthzVerified;



      /// HTTP status code observed on the latest `/healthz` verification probe.
  @JsonKey(
    
    name: r'healthz_status_code',
    required: false,
    includeIfNull: false,
  )


  final int? healthzStatusCode;



      /// UTC timestamp of the latest `/healthz` verification probe.
  @JsonKey(
    
    name: r'healthz_checked_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? healthzCheckedAt;



  @JsonKey(
    
    name: r'updated_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? updatedAt;



      /// Immutable platform admin audit row identifier for the latest mutation.
  @JsonKey(
    
    name: r'audit_id',
    required: false,
    includeIfNull: false,
  )


  final String? auditId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformBifrostStatus &&
      other.service == service &&
      other.health == health &&
      other.activeProviderPools == activeProviderPools &&
      other.googleBackendMode == googleBackendMode &&
      other.reloadMode == reloadMode &&
      other.revision == revision &&
      other.plane == plane &&
      other.credentialSource == credentialSource &&
      other.vertexProjectId == vertexProjectId &&
      other.vertexRegion == vertexRegion &&
      other.vertexRegions == vertexRegions &&
      other.vertexApiEnabled == vertexApiEnabled &&
      other.vertexIamReady == vertexIamReady &&
      other.routing == routing &&
      other.secretRevisions == secretRevisions &&
      other.lastAction == lastAction &&
      other.lastActionOutcome == lastActionOutcome &&
      other.healthzVerified == healthzVerified &&
      other.healthzStatusCode == healthzStatusCode &&
      other.healthzCheckedAt == healthzCheckedAt &&
      other.updatedAt == updatedAt &&
      other.auditId == auditId;

    @override
    int get hashCode =>
        service.hashCode +
        health.hashCode +
        activeProviderPools.hashCode +
        googleBackendMode.hashCode +
        reloadMode.hashCode +
        revision.hashCode +
        plane.hashCode +
        credentialSource.hashCode +
        vertexProjectId.hashCode +
        vertexRegion.hashCode +
        vertexRegions.hashCode +
        vertexApiEnabled.hashCode +
        vertexIamReady.hashCode +
        routing.hashCode +
        secretRevisions.hashCode +
        lastAction.hashCode +
        lastActionOutcome.hashCode +
        healthzVerified.hashCode +
        healthzStatusCode.hashCode +
        healthzCheckedAt.hashCode +
        updatedAt.hashCode +
        auditId.hashCode;

  factory PlatformBifrostStatus.fromJson(Map<String, dynamic> json) => _$PlatformBifrostStatusFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformBifrostStatusToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/token_class.dart';
import 'package:hugo_api/src/model/notification_endpoint_kind.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'device.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class Device {
  /// Returns a new [Device] instance.
  Device({

     this.id,

     this.name,

     this.kind,

     this.version,

     this.lastSeenAt,

     this.revokedAt,

     this.createdAt,

     this.endpointKind,

     this.tokenClass,

     this.expiresAt,

     this.reauthRequired,

     this.createdByUserId,

     this.createdByDisplayName,

     this.createdByEmail,

     this.runByUserId,

     this.runByDisplayName,

     this.runByEmail,

     this.currentPeriodCostCents,

     this.activeTaskCount,

     this.latestPipelinePromptVersion,
  });

      /// Canonical device ULID.
  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



      /// Human-readable device name.
  @JsonKey(
    
    name: r'name',
    required: false,
    includeIfNull: false,
  )


  final String? name;



      /// Device class (`desktop`, `server`, or `companion`).
  @JsonKey(
    
    name: r'kind',
    required: false,
    includeIfNull: false,
  )


  final String? kind;



      /// Last reported 5-part device build version.
  @JsonKey(
    
    name: r'version',
    required: false,
    includeIfNull: false,
  )


  final String? version;



      /// Last tunnel or API heartbeat timestamp (UTC RFC 3339).
  @JsonKey(
    
    name: r'last_seen_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? lastSeenAt;



      /// Revocation timestamp (UTC RFC 3339) when revoked; omitted for active devices.
  @JsonKey(
    
    name: r'revoked_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? revokedAt;



      /// Link completion timestamp (UTC RFC 3339).
  @JsonKey(
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;



  @JsonKey(
    
    name: r'endpoint_kind',
    required: false,
    includeIfNull: false,
  )


  final NotificationEndpointKind? endpointKind;



  @JsonKey(
    
    name: r'token_class',
    required: false,
    includeIfNull: false,
  )


  final TokenClass? tokenClass;



      /// Current device credential expiry timestamp (UTC RFC 3339).
  @JsonKey(
    
    name: r'expires_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? expiresAt;



      /// True when the device credential requires owner re-authorization (F31).
  @JsonKey(
    
    name: r'reauth_required',
    required: false,
    includeIfNull: false,
  )


  final bool? reauthRequired;



      /// Canonical ULID of the user who created/linked this bot server or companion (CR-035).
  @JsonKey(
    
    name: r'created_by_user_id',
    required: false,
    includeIfNull: false,
  )


  final String? createdByUserId;



      /// Display name of the user who created/linked this bot server or companion (CR-035).
  @JsonKey(
    
    name: r'created_by_display_name',
    required: false,
    includeIfNull: false,
  )


  final String? createdByDisplayName;



      /// Account email of the user who created/linked this bot server or companion (CR-035).
  @JsonKey(
    
    name: r'created_by_email',
    required: false,
    includeIfNull: false,
  )


  final String? createdByEmail;



      /// Canonical ULID of the user running/operating this bot server or companion (CR-035).
  @JsonKey(
    
    name: r'run_by_user_id',
    required: false,
    includeIfNull: false,
  )


  final String? runByUserId;



      /// Display name of the user running/operating this bot server or companion (CR-035).
  @JsonKey(
    
    name: r'run_by_display_name',
    required: false,
    includeIfNull: false,
  )


  final String? runByDisplayName;



      /// Account email of the user running/operating this bot server or companion (CR-035).
  @JsonKey(
    
    name: r'run_by_email',
    required: false,
    includeIfNull: false,
  )


  final String? runByEmail;



      /// Current billing period HUGO Cloud cost in cents attributed to this server/node (CR-035).
          // minimum: 0
  @JsonKey(
    
    name: r'current_period_cost_cents',
    required: false,
    includeIfNull: false,
  )


  final int? currentPeriodCostCents;



      /// Count of active tasks running or queued on this server/node (CR-035).
          // minimum: 0
  @JsonKey(
    
    name: r'active_task_count',
    required: false,
    includeIfNull: false,
  )


  final int? activeTaskCount;



      /// Latest platform pipeline & prompts release version available for sync (CR-035).
          // minimum: 0
  @JsonKey(
    
    name: r'latest_pipeline_prompt_version',
    required: false,
    includeIfNull: false,
  )


  final int? latestPipelinePromptVersion;





    @override
    bool operator ==(Object other) => identical(this, other) || other is Device &&
      other.id == id &&
      other.name == name &&
      other.kind == kind &&
      other.version == version &&
      other.lastSeenAt == lastSeenAt &&
      other.revokedAt == revokedAt &&
      other.createdAt == createdAt &&
      other.endpointKind == endpointKind &&
      other.tokenClass == tokenClass &&
      other.expiresAt == expiresAt &&
      other.reauthRequired == reauthRequired &&
      other.createdByUserId == createdByUserId &&
      other.createdByDisplayName == createdByDisplayName &&
      other.createdByEmail == createdByEmail &&
      other.runByUserId == runByUserId &&
      other.runByDisplayName == runByDisplayName &&
      other.runByEmail == runByEmail &&
      other.currentPeriodCostCents == currentPeriodCostCents &&
      other.activeTaskCount == activeTaskCount &&
      other.latestPipelinePromptVersion == latestPipelinePromptVersion;

    @override
    int get hashCode =>
        id.hashCode +
        name.hashCode +
        kind.hashCode +
        version.hashCode +
        lastSeenAt.hashCode +
        revokedAt.hashCode +
        createdAt.hashCode +
        endpointKind.hashCode +
        tokenClass.hashCode +
        expiresAt.hashCode +
        reauthRequired.hashCode +
        createdByUserId.hashCode +
        createdByDisplayName.hashCode +
        createdByEmail.hashCode +
        runByUserId.hashCode +
        runByDisplayName.hashCode +
        runByEmail.hashCode +
        currentPeriodCostCents.hashCode +
        activeTaskCount.hashCode +
        latestPipelinePromptVersion.hashCode;

  factory Device.fromJson(Map<String, dynamic> json) => _$DeviceFromJson(json);

  Map<String, dynamic> toJson() => _$DeviceToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


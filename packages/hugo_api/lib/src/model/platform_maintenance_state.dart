//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_maintenance_state.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformMaintenanceState {
  /// Returns a new [PlatformMaintenanceState] instance.
  PlatformMaintenanceState({

     this.maintenanceMode,

     this.drainState,

     this.cacheState,

     this.fleetVersion,

     this.fleetHealth,

     this.reason,

     this.updatedBy,

     this.version,

     this.auditId,

     this.updatedAt,
  });

  @JsonKey(
    
    name: r'maintenance_mode',
    required: false,
    includeIfNull: false,
  )


  final bool? maintenanceMode;



      /// Drain workflow state (`idle`, `draining`, `drained`).
  @JsonKey(
    
    name: r'drain_state',
    required: false,
    includeIfNull: false,
  )


  final String? drainState;



      /// Fleet cache state (`warm`, `reconciling`, `cold`).
  @JsonKey(
    
    name: r'cache_state',
    required: false,
    includeIfNull: false,
  )


  final String? cacheState;



  @JsonKey(
    
    name: r'fleet_version',
    required: false,
    includeIfNull: false,
  )


  final String? fleetVersion;



      /// Fleet health summary (`ok`, `degraded`, `maintenance`).
  @JsonKey(
    
    name: r'fleet_health',
    required: false,
    includeIfNull: false,
  )


  final String? fleetHealth;



      /// Optional operator reason for the latest maintenance state transition.
  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;



      /// Actor subject who last updated platform maintenance state.
  @JsonKey(
    
    name: r'updated_by',
    required: false,
    includeIfNull: false,
  )


  final String? updatedBy;



      /// Monotonically increasing optimistic concurrency version.
  @JsonKey(
    
    name: r'version',
    required: false,
    includeIfNull: false,
  )


  final int? version;



      /// Immutable platform admin audit row identifier recorded prior to the state change.
  @JsonKey(
    
    name: r'audit_id',
    required: false,
    includeIfNull: false,
  )


  final String? auditId;



  @JsonKey(
    
    name: r'updated_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? updatedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformMaintenanceState &&
      other.maintenanceMode == maintenanceMode &&
      other.drainState == drainState &&
      other.cacheState == cacheState &&
      other.fleetVersion == fleetVersion &&
      other.fleetHealth == fleetHealth &&
      other.reason == reason &&
      other.updatedBy == updatedBy &&
      other.version == version &&
      other.auditId == auditId &&
      other.updatedAt == updatedAt;

    @override
    int get hashCode =>
        maintenanceMode.hashCode +
        drainState.hashCode +
        cacheState.hashCode +
        fleetVersion.hashCode +
        fleetHealth.hashCode +
        reason.hashCode +
        updatedBy.hashCode +
        version.hashCode +
        auditId.hashCode +
        updatedAt.hashCode;

  factory PlatformMaintenanceState.fromJson(Map<String, dynamic> json) => _$PlatformMaintenanceStateFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformMaintenanceStateToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


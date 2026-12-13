//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'put_platform_maintenance_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PutPlatformMaintenanceRequest {
  /// Returns a new [PutPlatformMaintenanceRequest] instance.
  PutPlatformMaintenanceRequest({

     this.maintenanceMode,

     this.drainAction,

     this.drainState,

     this.cacheAction,

     this.cacheState,

     this.fleetHealth,

     this.reason,

     this.expectedVersion,
  });

  @JsonKey(
    
    name: r'maintenance_mode',
    required: false,
    includeIfNull: false,
  )


  final bool? maintenanceMode;



      /// Optional drain transition action (`start`, `stop`, `reset`, `complete`).
  @JsonKey(
    
    name: r'drain_action',
    required: false,
    includeIfNull: false,
  )


  final String? drainAction;



      /// Optional explicit drain state (`idle`, `draining`, `drained`).
  @JsonKey(
    
    name: r'drain_state',
    required: false,
    includeIfNull: false,
  )


  final String? drainState;



      /// Optional cache action (`reconcile`, `warm`, `invalidate`).
  @JsonKey(
    
    name: r'cache_action',
    required: false,
    includeIfNull: false,
  )


  final String? cacheAction;



      /// Optional explicit cache state (`warm`, `reconciling`, `cold`).
  @JsonKey(
    
    name: r'cache_state',
    required: false,
    includeIfNull: false,
  )


  final String? cacheState;



      /// Optional fleet health override (`ok`, `degraded`, `maintenance`).
  @JsonKey(
    
    name: r'fleet_health',
    required: false,
    includeIfNull: false,
  )


  final String? fleetHealth;



  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;



      /// Optional optimistic concurrency check; returns 409 Conflict on version mismatch.
  @JsonKey(
    
    name: r'expected_version',
    required: false,
    includeIfNull: false,
  )


  final int? expectedVersion;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PutPlatformMaintenanceRequest &&
      other.maintenanceMode == maintenanceMode &&
      other.drainAction == drainAction &&
      other.drainState == drainState &&
      other.cacheAction == cacheAction &&
      other.cacheState == cacheState &&
      other.fleetHealth == fleetHealth &&
      other.reason == reason &&
      other.expectedVersion == expectedVersion;

    @override
    int get hashCode =>
        maintenanceMode.hashCode +
        drainAction.hashCode +
        drainState.hashCode +
        cacheAction.hashCode +
        cacheState.hashCode +
        fleetHealth.hashCode +
        reason.hashCode +
        expectedVersion.hashCode;

  factory PutPlatformMaintenanceRequest.fromJson(Map<String, dynamic> json) => _$PutPlatformMaintenanceRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PutPlatformMaintenanceRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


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

     this.updatedAt,
  });

  @JsonKey(
    
    name: r'maintenance_mode',
    required: false,
    includeIfNull: false,
  )


  final bool? maintenanceMode;



  @JsonKey(
    
    name: r'drain_state',
    required: false,
    includeIfNull: false,
  )


  final String? drainState;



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



  @JsonKey(
    
    name: r'fleet_health',
    required: false,
    includeIfNull: false,
  )


  final String? fleetHealth;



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
      other.updatedAt == updatedAt;

    @override
    int get hashCode =>
        maintenanceMode.hashCode +
        drainState.hashCode +
        cacheState.hashCode +
        fleetVersion.hashCode +
        fleetHealth.hashCode +
        updatedAt.hashCode;

  factory PlatformMaintenanceState.fromJson(Map<String, dynamic> json) => _$PlatformMaintenanceStateFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformMaintenanceStateToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


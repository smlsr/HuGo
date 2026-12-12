//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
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



  @JsonKey(
    
    name: r'google_backend_mode',
    required: false,
    includeIfNull: false,
  )


  final String? googleBackendMode;



  @JsonKey(
    
    name: r'reload_mode',
    required: false,
    includeIfNull: false,
  )


  final String? reloadMode;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformBifrostStatus &&
      other.service == service &&
      other.health == health &&
      other.activeProviderPools == activeProviderPools &&
      other.googleBackendMode == googleBackendMode &&
      other.reloadMode == reloadMode;

    @override
    int get hashCode =>
        service.hashCode +
        health.hashCode +
        activeProviderPools.hashCode +
        googleBackendMode.hashCode +
        reloadMode.hashCode;

  factory PlatformBifrostStatus.fromJson(Map<String, dynamic> json) => _$PlatformBifrostStatusFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformBifrostStatusToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/inference_routing_plane.dart';
import 'package:hugo_api/src/model/platform_bifrost_provider.dart';
import 'package:hugo_api/src/model/platform_inference_metering_summary.dart';
import 'package:hugo_api/src/model/inference_model.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_bifrost_overview.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformBifrostOverview {
  /// Returns a new [PlatformBifrostOverview] instance.
  PlatformBifrostOverview({

    required  this.serviceName,

    required  this.routingPlane,

    required  this.boundaryPolicy,

    required  this.routerHealth,

    required  this.googleBackendMode,

    required  this.activeProviderPools,

    required  this.upstreamProviders,

    required  this.offeredModels,

     this.enabledModels,

    required  this.metering,
  });

  @JsonKey(
    
    name: r'service_name',
    required: true,
    includeIfNull: false,
  )


  final String serviceName;



  @JsonKey(
    
    name: r'routing_plane',
    required: true,
    includeIfNull: false,
  )


  final InferenceRoutingPlane routingPlane;



  @JsonKey(
    
    name: r'boundary_policy',
    required: true,
    includeIfNull: false,
  )


  final String boundaryPolicy;



  @JsonKey(
    
    name: r'router_health',
    required: true,
    includeIfNull: false,
  )


  final String routerHealth;



  @JsonKey(
    
    name: r'google_backend_mode',
    required: true,
    includeIfNull: false,
  )


  final String googleBackendMode;



  @JsonKey(
    
    name: r'active_provider_pools',
    required: true,
    includeIfNull: false,
  )


  final List<String> activeProviderPools;



  @JsonKey(
    
    name: r'upstream_providers',
    required: true,
    includeIfNull: false,
  )


  final List<PlatformBifrostProvider> upstreamProviders;



  @JsonKey(
    
    name: r'offered_models',
    required: true,
    includeIfNull: false,
  )


  final List<InferenceModel> offeredModels;



      /// Model IDs currently enabled on the Cloud Bifrost Router (`CR-034`).
  @JsonKey(
    
    name: r'enabled_models',
    required: false,
    includeIfNull: false,
  )


  final List<String>? enabledModels;



  @JsonKey(
    
    name: r'metering',
    required: true,
    includeIfNull: false,
  )


  final PlatformInferenceMeteringSummary metering;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformBifrostOverview &&
      other.serviceName == serviceName &&
      other.routingPlane == routingPlane &&
      other.boundaryPolicy == boundaryPolicy &&
      other.routerHealth == routerHealth &&
      other.googleBackendMode == googleBackendMode &&
      other.activeProviderPools == activeProviderPools &&
      other.upstreamProviders == upstreamProviders &&
      other.offeredModels == offeredModels &&
      other.enabledModels == enabledModels &&
      other.metering == metering;

    @override
    int get hashCode =>
        serviceName.hashCode +
        routingPlane.hashCode +
        boundaryPolicy.hashCode +
        routerHealth.hashCode +
        googleBackendMode.hashCode +
        activeProviderPools.hashCode +
        upstreamProviders.hashCode +
        offeredModels.hashCode +
        enabledModels.hashCode +
        metering.hashCode;

  factory PlatformBifrostOverview.fromJson(Map<String, dynamic> json) => _$PlatformBifrostOverviewFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformBifrostOverviewToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


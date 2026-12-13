//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/platform_bifrost_circuit_breaker.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_bifrost_routing_policy.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformBifrostRoutingPolicy {
  /// Returns a new [PlatformBifrostRoutingPolicy] instance.
  PlatformBifrostRoutingPolicy({

     this.defaultProvider,

     this.fallbackOrder,

     this.circuitBreaker,
  });

      /// Primary upstream provider pool (`google`, `openai`, `anthropic`, `xai`).
  @JsonKey(
    
    name: r'default_provider',
    required: false,
    includeIfNull: false,
  )


  final String? defaultProvider;



      /// Ordered list of platform-managed fallback upstream provider pools.
  @JsonKey(
    
    name: r'fallback_order',
    required: false,
    includeIfNull: false,
  )


  final List<String>? fallbackOrder;



  @JsonKey(
    
    name: r'circuit_breaker',
    required: false,
    includeIfNull: false,
  )


  final PlatformBifrostCircuitBreaker? circuitBreaker;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformBifrostRoutingPolicy &&
      other.defaultProvider == defaultProvider &&
      other.fallbackOrder == fallbackOrder &&
      other.circuitBreaker == circuitBreaker;

    @override
    int get hashCode =>
        defaultProvider.hashCode +
        fallbackOrder.hashCode +
        circuitBreaker.hashCode;

  factory PlatformBifrostRoutingPolicy.fromJson(Map<String, dynamic> json) => _$PlatformBifrostRoutingPolicyFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformBifrostRoutingPolicyToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_bifrost_circuit_breaker.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformBifrostCircuitBreaker {
  /// Returns a new [PlatformBifrostCircuitBreaker] instance.
  PlatformBifrostCircuitBreaker({

     this.failureThreshold,

     this.cooldownSeconds,

     this.halfOpenMaxCalls,

     this.state,
  });

      /// Consecutive upstream failures before opening the provider circuit.
          // minimum: 1
  @JsonKey(
    
    name: r'failure_threshold',
    required: false,
    includeIfNull: false,
  )


  final int? failureThreshold;



      /// Cooldown period in seconds before transitioning to half-open.
          // minimum: 1
  @JsonKey(
    
    name: r'cooldown_seconds',
    required: false,
    includeIfNull: false,
  )


  final int? cooldownSeconds;



      /// Probe requests allowed while the circuit is half-open.
          // minimum: 1
  @JsonKey(
    
    name: r'half_open_max_calls',
    required: false,
    includeIfNull: false,
  )


  final int? halfOpenMaxCalls;



      /// Observed aggregate circuit state (`closed`, `open`, `half_open`).
  @JsonKey(
    
    name: r'state',
    required: false,
    includeIfNull: false,
  )


  final String? state;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformBifrostCircuitBreaker &&
      other.failureThreshold == failureThreshold &&
      other.cooldownSeconds == cooldownSeconds &&
      other.halfOpenMaxCalls == halfOpenMaxCalls &&
      other.state == state;

    @override
    int get hashCode =>
        failureThreshold.hashCode +
        cooldownSeconds.hashCode +
        halfOpenMaxCalls.hashCode +
        state.hashCode;

  factory PlatformBifrostCircuitBreaker.fromJson(Map<String, dynamic> json) => _$PlatformBifrostCircuitBreakerFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformBifrostCircuitBreakerToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


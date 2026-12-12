//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_token_policy_put_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformTokenPolicyPutRequest {
  /// Returns a new [PlatformTokenPolicyPutRequest] instance.
  PlatformTokenPolicyPutRequest({

    required  this.defaultAccessTtlSeconds,

    required  this.defaultMaxLifetimeSeconds,

    required  this.defaultIdleExpirySeconds,

    required  this.minAccessTtlSeconds,

    required  this.maxAccessTtlSeconds,

    required  this.minMaxLifetimeSec,

    required  this.maxLifetimeCeilingSeconds,

    required  this.minIdleExpirySec,

    required  this.maxIdleExpirySec,

    required  this.reauthGraceSec,
  });

          // minimum: 60
  @JsonKey(
    
    name: r'default_access_ttl_seconds',
    required: true,
    includeIfNull: false,
  )


  final int defaultAccessTtlSeconds;



          // minimum: 300
  @JsonKey(
    
    name: r'default_max_lifetime_seconds',
    required: true,
    includeIfNull: false,
  )


  final int defaultMaxLifetimeSeconds;



          // minimum: 60
  @JsonKey(
    
    name: r'default_idle_expiry_seconds',
    required: true,
    includeIfNull: false,
  )


  final int defaultIdleExpirySeconds;



          // minimum: 60
  @JsonKey(
    
    name: r'min_access_ttl_seconds',
    required: true,
    includeIfNull: false,
  )


  final int minAccessTtlSeconds;



          // minimum: 60
  @JsonKey(
    
    name: r'max_access_ttl_seconds',
    required: true,
    includeIfNull: false,
  )


  final int maxAccessTtlSeconds;



      /// Hard platform lower bound on tenant `max_lifetime_seconds`.
          // minimum: 300
  @JsonKey(
    
    name: r'min_max_lifetime_sec',
    required: true,
    includeIfNull: false,
  )


  final int minMaxLifetimeSec;



          // minimum: 300
  @JsonKey(
    
    name: r'max_lifetime_ceiling_seconds',
    required: true,
    includeIfNull: false,
  )


  final int maxLifetimeCeilingSeconds;



      /// Hard platform lower bound on tenant `idle_expiry_seconds`.
          // minimum: 60
  @JsonKey(
    
    name: r'min_idle_expiry_sec',
    required: true,
    includeIfNull: false,
  )


  final int minIdleExpirySec;



      /// Hard platform upper bound on tenant `idle_expiry_seconds`.
          // minimum: 60
  @JsonKey(
    
    name: r'max_idle_expiry_sec',
    required: true,
    includeIfNull: false,
  )


  final int maxIdleExpirySec;



      /// Default platform re-auth grace window in seconds.
          // minimum: 0
  @JsonKey(
    
    name: r'reauth_grace_sec',
    required: true,
    includeIfNull: false,
  )


  final int reauthGraceSec;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformTokenPolicyPutRequest &&
      other.defaultAccessTtlSeconds == defaultAccessTtlSeconds &&
      other.defaultMaxLifetimeSeconds == defaultMaxLifetimeSeconds &&
      other.defaultIdleExpirySeconds == defaultIdleExpirySeconds &&
      other.minAccessTtlSeconds == minAccessTtlSeconds &&
      other.maxAccessTtlSeconds == maxAccessTtlSeconds &&
      other.minMaxLifetimeSec == minMaxLifetimeSec &&
      other.maxLifetimeCeilingSeconds == maxLifetimeCeilingSeconds &&
      other.minIdleExpirySec == minIdleExpirySec &&
      other.maxIdleExpirySec == maxIdleExpirySec &&
      other.reauthGraceSec == reauthGraceSec;

    @override
    int get hashCode =>
        defaultAccessTtlSeconds.hashCode +
        defaultMaxLifetimeSeconds.hashCode +
        defaultIdleExpirySeconds.hashCode +
        minAccessTtlSeconds.hashCode +
        maxAccessTtlSeconds.hashCode +
        minMaxLifetimeSec.hashCode +
        maxLifetimeCeilingSeconds.hashCode +
        minIdleExpirySec.hashCode +
        maxIdleExpirySec.hashCode +
        reauthGraceSec.hashCode;

  factory PlatformTokenPolicyPutRequest.fromJson(Map<String, dynamic> json) => _$PlatformTokenPolicyPutRequestFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformTokenPolicyPutRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/token_class.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'token_policy.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class TokenPolicy {
  /// Returns a new [TokenPolicy] instance.
  TokenPolicy({

    required  this.tokenClass,

    required  this.accessTtlSeconds,

    required  this.maxLifetimeSeconds,

    required  this.idleExpirySeconds,

    required  this.reauthNotifyBeforeSeconds,

    required  this.reauthGraceSec,

     this.platformMinAccessTtlSeconds,

     this.platformMaxAccessTtlSeconds,

     this.minMaxLifetimeSec,

     this.platformMaxLifetimeSeconds,

     this.minIdleExpirySec,

     this.maxIdleExpirySec,

    required  this.updatedAt,
  });

  @JsonKey(
    
    name: r'token_class',
    required: true,
    includeIfNull: false,
  )


  final TokenClass tokenClass;



          // minimum: 60
  @JsonKey(
    
    name: r'access_ttl_seconds',
    required: true,
    includeIfNull: false,
  )


  final int accessTtlSeconds;



          // minimum: 300
  @JsonKey(
    
    name: r'max_lifetime_seconds',
    required: true,
    includeIfNull: false,
  )


  final int maxLifetimeSeconds;



          // minimum: 60
  @JsonKey(
    
    name: r'idle_expiry_seconds',
    required: true,
    includeIfNull: false,
  )


  final int idleExpirySeconds;



          // minimum: 0
  @JsonKey(
    
    name: r'reauth_notify_before_seconds',
    required: true,
    includeIfNull: false,
  )


  final int reauthNotifyBeforeSeconds;



      /// Re-auth grace window in seconds allowing parked companion/subagent sessions to request owner re-auth before hard cutoff.
          // minimum: 0
  @JsonKey(
    
    name: r'reauth_grace_sec',
    required: true,
    includeIfNull: false,
  )


  final int reauthGraceSec;



  @JsonKey(
    
    name: r'platform_min_access_ttl_seconds',
    required: false,
    includeIfNull: false,
  )


  final int? platformMinAccessTtlSeconds;



  @JsonKey(
    
    name: r'platform_max_access_ttl_seconds',
    required: false,
    includeIfNull: false,
  )


  final int? platformMaxAccessTtlSeconds;



      /// Inherited platform lower bound for `max_lifetime_seconds`.
          // minimum: 300
  @JsonKey(
    
    name: r'min_max_lifetime_sec',
    required: false,
    includeIfNull: false,
  )


  final int? minMaxLifetimeSec;



      /// Inherited platform upper bound for `max_lifetime_seconds`.
  @JsonKey(
    
    name: r'platform_max_lifetime_seconds',
    required: false,
    includeIfNull: false,
  )


  final int? platformMaxLifetimeSeconds;



      /// Inherited platform lower bound for `idle_expiry_seconds`.
          // minimum: 60
  @JsonKey(
    
    name: r'min_idle_expiry_sec',
    required: false,
    includeIfNull: false,
  )


  final int? minIdleExpirySec;



      /// Inherited platform upper bound for `idle_expiry_seconds`.
          // minimum: 60
  @JsonKey(
    
    name: r'max_idle_expiry_sec',
    required: false,
    includeIfNull: false,
  )


  final int? maxIdleExpirySec;



  @JsonKey(
    
    name: r'updated_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime updatedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is TokenPolicy &&
      other.tokenClass == tokenClass &&
      other.accessTtlSeconds == accessTtlSeconds &&
      other.maxLifetimeSeconds == maxLifetimeSeconds &&
      other.idleExpirySeconds == idleExpirySeconds &&
      other.reauthNotifyBeforeSeconds == reauthNotifyBeforeSeconds &&
      other.reauthGraceSec == reauthGraceSec &&
      other.platformMinAccessTtlSeconds == platformMinAccessTtlSeconds &&
      other.platformMaxAccessTtlSeconds == platformMaxAccessTtlSeconds &&
      other.minMaxLifetimeSec == minMaxLifetimeSec &&
      other.platformMaxLifetimeSeconds == platformMaxLifetimeSeconds &&
      other.minIdleExpirySec == minIdleExpirySec &&
      other.maxIdleExpirySec == maxIdleExpirySec &&
      other.updatedAt == updatedAt;

    @override
    int get hashCode =>
        tokenClass.hashCode +
        accessTtlSeconds.hashCode +
        maxLifetimeSeconds.hashCode +
        idleExpirySeconds.hashCode +
        reauthNotifyBeforeSeconds.hashCode +
        reauthGraceSec.hashCode +
        platformMinAccessTtlSeconds.hashCode +
        platformMaxAccessTtlSeconds.hashCode +
        minMaxLifetimeSec.hashCode +
        platformMaxLifetimeSeconds.hashCode +
        minIdleExpirySec.hashCode +
        maxIdleExpirySec.hashCode +
        updatedAt.hashCode;

  factory TokenPolicy.fromJson(Map<String, dynamic> json) => _$TokenPolicyFromJson(json);

  Map<String, dynamic> toJson() => _$TokenPolicyToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


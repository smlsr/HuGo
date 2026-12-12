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

     this.platformMinAccessTtlSeconds,

     this.platformMaxLifetimeSeconds,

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



  @JsonKey(
    
    name: r'platform_min_access_ttl_seconds',
    required: false,
    includeIfNull: false,
  )


  final int? platformMinAccessTtlSeconds;



  @JsonKey(
    
    name: r'platform_max_lifetime_seconds',
    required: false,
    includeIfNull: false,
  )


  final int? platformMaxLifetimeSeconds;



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
      other.platformMinAccessTtlSeconds == platformMinAccessTtlSeconds &&
      other.platformMaxLifetimeSeconds == platformMaxLifetimeSeconds &&
      other.updatedAt == updatedAt;

    @override
    int get hashCode =>
        tokenClass.hashCode +
        accessTtlSeconds.hashCode +
        maxLifetimeSeconds.hashCode +
        idleExpirySeconds.hashCode +
        reauthNotifyBeforeSeconds.hashCode +
        platformMinAccessTtlSeconds.hashCode +
        platformMaxLifetimeSeconds.hashCode +
        updatedAt.hashCode;

  factory TokenPolicy.fromJson(Map<String, dynamic> json) => _$TokenPolicyFromJson(json);

  Map<String, dynamic> toJson() => _$TokenPolicyToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'token_policy_put_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class TokenPolicyPutRequest {
  /// Returns a new [TokenPolicyPutRequest] instance.
  TokenPolicyPutRequest({

    required  this.accessTtlSeconds,

    required  this.maxLifetimeSeconds,

    required  this.idleExpirySeconds,

     this.reauthNotifyBeforeSeconds,

     this.reauthGraceSec,
  });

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
    required: false,
    includeIfNull: false,
  )


  final int? reauthNotifyBeforeSeconds;



      /// Optional tenant re-auth grace window in seconds (clamped to platform bounds).
          // minimum: 0
  @JsonKey(
    
    name: r'reauth_grace_sec',
    required: false,
    includeIfNull: false,
  )


  final int? reauthGraceSec;





    @override
    bool operator ==(Object other) => identical(this, other) || other is TokenPolicyPutRequest &&
      other.accessTtlSeconds == accessTtlSeconds &&
      other.maxLifetimeSeconds == maxLifetimeSeconds &&
      other.idleExpirySeconds == idleExpirySeconds &&
      other.reauthNotifyBeforeSeconds == reauthNotifyBeforeSeconds &&
      other.reauthGraceSec == reauthGraceSec;

    @override
    int get hashCode =>
        accessTtlSeconds.hashCode +
        maxLifetimeSeconds.hashCode +
        idleExpirySeconds.hashCode +
        reauthNotifyBeforeSeconds.hashCode +
        reauthGraceSec.hashCode;

  factory TokenPolicyPutRequest.fromJson(Map<String, dynamic> json) => _$TokenPolicyPutRequestFromJson(json);

  Map<String, dynamic> toJson() => _$TokenPolicyPutRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


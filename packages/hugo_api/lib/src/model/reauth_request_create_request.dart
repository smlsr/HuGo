//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/token_class.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'reauth_request_create_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ReauthRequestCreateRequest {
  /// Returns a new [ReauthRequestCreateRequest] instance.
  ReauthRequestCreateRequest({

    required  this.tokenClass,

     this.deviceId,

     this.sessionId,

     this.parkedRunId,

    required  this.reason,

     this.proof,
  });

  @JsonKey(
    
    name: r'token_class',
    required: true,
    includeIfNull: false,
  )


  final TokenClass tokenClass;



      /// Linked companion device ULID (required for `companion_daemon`).
  @JsonKey(
    
    name: r'device_id',
    required: false,
    includeIfNull: false,
  )


  final String? deviceId;



      /// Prior expired or expiring session ULID (optional).
  @JsonKey(
    
    name: r'session_id',
    required: false,
    includeIfNull: false,
  )


  final String? sessionId;



      /// Optional parked run or subagent task ULID to resume automatically after approval.
  @JsonKey(
    
    name: r'parked_run_id',
    required: false,
    includeIfNull: false,
  )


  final String? parkedRunId;



      /// Machine-readable re-auth trigger (e.g. `token_expired`, `max_lifetime_reached`, `revoked`).
  @JsonKey(
    
    name: r'reason',
    required: true,
    includeIfNull: false,
  )


  final String reason;



      /// Ed25519 signature or expired token handle proving companion/subagent continuity.
  @JsonKey(
    
    name: r'proof',
    required: false,
    includeIfNull: false,
  )


  final String? proof;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ReauthRequestCreateRequest &&
      other.tokenClass == tokenClass &&
      other.deviceId == deviceId &&
      other.sessionId == sessionId &&
      other.parkedRunId == parkedRunId &&
      other.reason == reason &&
      other.proof == proof;

    @override
    int get hashCode =>
        tokenClass.hashCode +
        deviceId.hashCode +
        sessionId.hashCode +
        parkedRunId.hashCode +
        reason.hashCode +
        proof.hashCode;

  factory ReauthRequestCreateRequest.fromJson(Map<String, dynamic> json) => _$ReauthRequestCreateRequestFromJson(json);

  Map<String, dynamic> toJson() => _$ReauthRequestCreateRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


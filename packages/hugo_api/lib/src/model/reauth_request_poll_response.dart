//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/reauth_status.dart';
import 'package:hugo_api/src/model/session.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'reauth_request_poll_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ReauthRequestPollResponse {
  /// Returns a new [ReauthRequestPollResponse] instance.
  ReauthRequestPollResponse({

    required  this.requestId,

    required  this.status,

     this.intervalSeconds,

    required  this.expiresAt,

     this.session,
  });

  @JsonKey(
    
    name: r'request_id',
    required: true,
    includeIfNull: false,
  )


  final String requestId;



  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final ReauthStatus status;



  @JsonKey(
    
    name: r'interval_seconds',
    required: false,
    includeIfNull: false,
  )


  final int? intervalSeconds;



  @JsonKey(
    
    name: r'expires_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime expiresAt;



  @JsonKey(
    
    name: r'session',
    required: false,
    includeIfNull: false,
  )


  final Session? session;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ReauthRequestPollResponse &&
      other.requestId == requestId &&
      other.status == status &&
      other.intervalSeconds == intervalSeconds &&
      other.expiresAt == expiresAt &&
      other.session == session;

    @override
    int get hashCode =>
        requestId.hashCode +
        status.hashCode +
        intervalSeconds.hashCode +
        expiresAt.hashCode +
        session.hashCode;

  factory ReauthRequestPollResponse.fromJson(Map<String, dynamic> json) => _$ReauthRequestPollResponseFromJson(json);

  Map<String, dynamic> toJson() => _$ReauthRequestPollResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


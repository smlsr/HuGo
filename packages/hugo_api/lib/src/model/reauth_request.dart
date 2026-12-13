//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/reauth_status.dart';
import 'package:hugo_api/src/model/token_class.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'reauth_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ReauthRequest {
  /// Returns a new [ReauthRequest] instance.
  ReauthRequest({

    required  this.id,

    required  this.tokenClass,

     this.deviceId,

     this.deviceName,

     this.parkedRunId,

    required  this.status,

    required  this.reason,

    required  this.expiresAt,

     this.approvedAt,

    required  this.createdAt,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'token_class',
    required: true,
    includeIfNull: false,
  )


  final TokenClass tokenClass;



  @JsonKey(
    
    name: r'device_id',
    required: false,
    includeIfNull: false,
  )


  final String? deviceId;



  @JsonKey(
    
    name: r'device_name',
    required: false,
    includeIfNull: false,
  )


  final String? deviceName;



  @JsonKey(
    
    name: r'parked_run_id',
    required: false,
    includeIfNull: false,
  )


  final String? parkedRunId;



  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final ReauthStatus status;



  @JsonKey(
    
    name: r'reason',
    required: true,
    includeIfNull: false,
  )


  final String reason;



  @JsonKey(
    
    name: r'expires_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime expiresAt;



  @JsonKey(
    
    name: r'approved_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? approvedAt;



  @JsonKey(
    
    name: r'created_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime createdAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ReauthRequest &&
      other.id == id &&
      other.tokenClass == tokenClass &&
      other.deviceId == deviceId &&
      other.deviceName == deviceName &&
      other.parkedRunId == parkedRunId &&
      other.status == status &&
      other.reason == reason &&
      other.expiresAt == expiresAt &&
      other.approvedAt == approvedAt &&
      other.createdAt == createdAt;

    @override
    int get hashCode =>
        id.hashCode +
        tokenClass.hashCode +
        deviceId.hashCode +
        deviceName.hashCode +
        parkedRunId.hashCode +
        status.hashCode +
        reason.hashCode +
        expiresAt.hashCode +
        approvedAt.hashCode +
        createdAt.hashCode;

  factory ReauthRequest.fromJson(Map<String, dynamic> json) => _$ReauthRequestFromJson(json);

  Map<String, dynamic> toJson() => _$ReauthRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


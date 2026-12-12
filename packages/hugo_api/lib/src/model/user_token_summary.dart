//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/token_class.dart';
import 'package:hugo_api/src/model/notification_endpoint_kind.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'user_token_summary.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class UserTokenSummary {
  /// Returns a new [UserTokenSummary] instance.
  UserTokenSummary({

    required  this.id,

    required  this.tokenClass,

    required  this.label,

     this.deviceId,

     this.endpointKind,

    required  this.current,

    required  this.reauthRequired,

     this.reauthReason,

    required  this.expiresAt,

     this.maxExpiresAt,

     this.idleExpiresAt,

     this.lastUsedAt,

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
    
    name: r'label',
    required: true,
    includeIfNull: false,
  )


  final String label;



  @JsonKey(
    
    name: r'device_id',
    required: false,
    includeIfNull: false,
  )


  final String? deviceId;



  @JsonKey(
    
    name: r'endpoint_kind',
    required: false,
    includeIfNull: false,
  )


  final NotificationEndpointKind? endpointKind;



  @JsonKey(
    
    name: r'current',
    required: true,
    includeIfNull: false,
  )


  final bool current;



  @JsonKey(
    
    name: r'reauth_required',
    required: true,
    includeIfNull: false,
  )


  final bool reauthRequired;



      /// Machine-readable reason why re-authorization is required when `reauth_required` is true.
  @JsonKey(
    
    name: r'reauth_reason',
    required: false,
    includeIfNull: false,
  )


  final String? reauthReason;



  @JsonKey(
    
    name: r'expires_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime expiresAt;



  @JsonKey(
    
    name: r'max_expires_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? maxExpiresAt;



  @JsonKey(
    
    name: r'idle_expires_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? idleExpiresAt;



  @JsonKey(
    
    name: r'last_used_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? lastUsedAt;



  @JsonKey(
    
    name: r'created_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime createdAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is UserTokenSummary &&
      other.id == id &&
      other.tokenClass == tokenClass &&
      other.label == label &&
      other.deviceId == deviceId &&
      other.endpointKind == endpointKind &&
      other.current == current &&
      other.reauthRequired == reauthRequired &&
      other.reauthReason == reauthReason &&
      other.expiresAt == expiresAt &&
      other.maxExpiresAt == maxExpiresAt &&
      other.idleExpiresAt == idleExpiresAt &&
      other.lastUsedAt == lastUsedAt &&
      other.createdAt == createdAt;

    @override
    int get hashCode =>
        id.hashCode +
        tokenClass.hashCode +
        label.hashCode +
        deviceId.hashCode +
        endpointKind.hashCode +
        current.hashCode +
        reauthRequired.hashCode +
        reauthReason.hashCode +
        expiresAt.hashCode +
        maxExpiresAt.hashCode +
        idleExpiresAt.hashCode +
        lastUsedAt.hashCode +
        createdAt.hashCode;

  factory UserTokenSummary.fromJson(Map<String, dynamic> json) => _$UserTokenSummaryFromJson(json);

  Map<String, dynamic> toJson() => _$UserTokenSummaryToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


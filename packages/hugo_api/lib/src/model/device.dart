//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/token_class.dart';
import 'package:hugo_api/src/model/notification_endpoint_kind.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'device.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class Device {
  /// Returns a new [Device] instance.
  Device({

     this.id,

     this.name,

     this.kind,

     this.version,

     this.lastSeenAt,

     this.revokedAt,

     this.createdAt,

     this.endpointKind,

     this.tokenClass,

     this.expiresAt,

     this.reauthRequired,
  });

      /// Canonical device ULID.
  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



      /// Human-readable device name.
  @JsonKey(
    
    name: r'name',
    required: false,
    includeIfNull: false,
  )


  final String? name;



      /// Device class (`desktop`, `server`, or `companion`).
  @JsonKey(
    
    name: r'kind',
    required: false,
    includeIfNull: false,
  )


  final String? kind;



      /// Last reported 5-part device build version.
  @JsonKey(
    
    name: r'version',
    required: false,
    includeIfNull: false,
  )


  final String? version;



      /// Last tunnel or API heartbeat timestamp (UTC RFC 3339).
  @JsonKey(
    
    name: r'last_seen_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? lastSeenAt;



      /// Revocation timestamp (UTC RFC 3339) when revoked; omitted for active devices.
  @JsonKey(
    
    name: r'revoked_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? revokedAt;



      /// Link completion timestamp (UTC RFC 3339).
  @JsonKey(
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;



  @JsonKey(
    
    name: r'endpoint_kind',
    required: false,
    includeIfNull: false,
  )


  final NotificationEndpointKind? endpointKind;



  @JsonKey(
    
    name: r'token_class',
    required: false,
    includeIfNull: false,
  )


  final TokenClass? tokenClass;



      /// Current device credential expiry timestamp (UTC RFC 3339).
  @JsonKey(
    
    name: r'expires_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? expiresAt;



      /// True when the device credential requires owner re-authorization (F31).
  @JsonKey(
    
    name: r'reauth_required',
    required: false,
    includeIfNull: false,
  )


  final bool? reauthRequired;





    @override
    bool operator ==(Object other) => identical(this, other) || other is Device &&
      other.id == id &&
      other.name == name &&
      other.kind == kind &&
      other.version == version &&
      other.lastSeenAt == lastSeenAt &&
      other.revokedAt == revokedAt &&
      other.createdAt == createdAt &&
      other.endpointKind == endpointKind &&
      other.tokenClass == tokenClass &&
      other.expiresAt == expiresAt &&
      other.reauthRequired == reauthRequired;

    @override
    int get hashCode =>
        id.hashCode +
        name.hashCode +
        kind.hashCode +
        version.hashCode +
        lastSeenAt.hashCode +
        revokedAt.hashCode +
        createdAt.hashCode +
        endpointKind.hashCode +
        tokenClass.hashCode +
        expiresAt.hashCode +
        reauthRequired.hashCode;

  factory Device.fromJson(Map<String, dynamic> json) => _$DeviceFromJson(json);

  Map<String, dynamic> toJson() => _$DeviceToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


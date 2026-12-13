//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/public_service_health_status.dart';
import 'package:hugo_api/src/model/public_service_parity.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'public_service_status.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PublicServiceStatus {
  /// Returns a new [PublicServiceStatus] instance.
  PublicServiceStatus({

    required  this.id,

    required  this.displayName,

    required  this.area,

    required  this.role,

    required  this.optional,

    required  this.status,

    required  this.version,

    required  this.parity,

    required  this.latencyMs,

    required  this.uptimeSeconds,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'displayName',
    required: true,
    includeIfNull: false,
  )


  final String displayName;



  @JsonKey(
    
    name: r'area',
    required: true,
    includeIfNull: false,
  )


  final String area;



  @JsonKey(
    
    name: r'role',
    required: true,
    includeIfNull: false,
  )


  final String role;



  @JsonKey(
    
    name: r'optional',
    required: true,
    includeIfNull: false,
  )


  final bool optional;



  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final PublicServiceHealthStatus status;



  @JsonKey(
    
    name: r'version',
    required: true,
    includeIfNull: false,
  )


  final String version;



  @JsonKey(
    
    name: r'parity',
    required: true,
    includeIfNull: false,
  )


  final PublicServiceParity parity;



          // minimum: 0
  @JsonKey(
    
    name: r'latencyMs',
    required: true,
    includeIfNull: false,
  )


  final int latencyMs;



          // minimum: 0
  @JsonKey(
    
    name: r'uptimeSeconds',
    required: true,
    includeIfNull: false,
  )


  final int uptimeSeconds;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PublicServiceStatus &&
      other.id == id &&
      other.displayName == displayName &&
      other.area == area &&
      other.role == role &&
      other.optional == optional &&
      other.status == status &&
      other.version == version &&
      other.parity == parity &&
      other.latencyMs == latencyMs &&
      other.uptimeSeconds == uptimeSeconds;

    @override
    int get hashCode =>
        id.hashCode +
        displayName.hashCode +
        area.hashCode +
        role.hashCode +
        optional.hashCode +
        status.hashCode +
        version.hashCode +
        parity.hashCode +
        latencyMs.hashCode +
        uptimeSeconds.hashCode;

  factory PublicServiceStatus.fromJson(Map<String, dynamic> json) => _$PublicServiceStatusFromJson(json);

  Map<String, dynamic> toJson() => _$PublicServiceStatusToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


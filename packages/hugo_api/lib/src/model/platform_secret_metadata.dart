//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_secret_metadata.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformSecretMetadata {
  /// Returns a new [PlatformSecretMetadata] instance.
  PlatformSecretMetadata({

     this.id,

     this.name,

     this.plane,

     this.provider,

     this.fingerprint,

     this.version,

     this.rotatedAt,

     this.health,
  });

  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



  @JsonKey(
    
    name: r'name',
    required: false,
    includeIfNull: false,
  )


  final String? name;



  @JsonKey(
    
    name: r'plane',
    required: false,
    includeIfNull: false,
  )


  final String? plane;



  @JsonKey(
    
    name: r'provider',
    required: false,
    includeIfNull: false,
  )


  final String? provider;



  @JsonKey(
    
    name: r'fingerprint',
    required: false,
    includeIfNull: false,
  )


  final String? fingerprint;



  @JsonKey(
    
    name: r'version',
    required: false,
    includeIfNull: false,
  )


  final String? version;



  @JsonKey(
    
    name: r'rotated_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? rotatedAt;



  @JsonKey(
    
    name: r'health',
    required: false,
    includeIfNull: false,
  )


  final String? health;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformSecretMetadata &&
      other.id == id &&
      other.name == name &&
      other.plane == plane &&
      other.provider == provider &&
      other.fingerprint == fingerprint &&
      other.version == version &&
      other.rotatedAt == rotatedAt &&
      other.health == health;

    @override
    int get hashCode =>
        id.hashCode +
        name.hashCode +
        plane.hashCode +
        provider.hashCode +
        fingerprint.hashCode +
        version.hashCode +
        rotatedAt.hashCode +
        health.hashCode;

  factory PlatformSecretMetadata.fromJson(Map<String, dynamic> json) => _$PlatformSecretMetadataFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformSecretMetadataToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


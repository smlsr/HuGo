//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_bifrost_provider.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformBifrostProvider {
  /// Returns a new [PlatformBifrostProvider] instance.
  PlatformBifrostProvider({

     this.providerId,

     this.provider,

     this.credentialSource,

     this.health,

     this.fingerprint,

     this.rotatedAt,
  });

  @JsonKey(
    
    name: r'provider_id',
    required: false,
    includeIfNull: false,
  )


  final String? providerId;



  @JsonKey(
    
    name: r'provider',
    required: false,
    includeIfNull: false,
  )


  final String? provider;



  @JsonKey(
    
    name: r'credential_source',
    required: false,
    includeIfNull: false,
  )


  final String? credentialSource;



  @JsonKey(
    
    name: r'health',
    required: false,
    includeIfNull: false,
  )


  final String? health;



  @JsonKey(
    
    name: r'fingerprint',
    required: false,
    includeIfNull: false,
  )


  final String? fingerprint;



  @JsonKey(
    
    name: r'rotated_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? rotatedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformBifrostProvider &&
      other.providerId == providerId &&
      other.provider == provider &&
      other.credentialSource == credentialSource &&
      other.health == health &&
      other.fingerprint == fingerprint &&
      other.rotatedAt == rotatedAt;

    @override
    int get hashCode =>
        providerId.hashCode +
        provider.hashCode +
        credentialSource.hashCode +
        health.hashCode +
        fingerprint.hashCode +
        rotatedAt.hashCode;

  factory PlatformBifrostProvider.fromJson(Map<String, dynamic> json) => _$PlatformBifrostProviderFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformBifrostProviderToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


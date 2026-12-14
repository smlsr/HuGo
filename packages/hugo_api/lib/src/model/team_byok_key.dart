//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/byok_provider.dart';
import 'package:hugo_api/src/model/inference_routing_plane.dart';
import 'package:hugo_api/src/model/byok_key_status.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'team_byok_key.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class TeamByokKey {
  /// Returns a new [TeamByokKey] instance.
  TeamByokKey({

    required  this.id,

    required  this.accountId,

    required  this.provider,

    required  this.providerDisplayName,

    required  this.label,

     this.baseUrl,

    required  this.routingPlane,

    required  this.fingerprint,

    required  this.status,

    required  this.version,

     this.createdBy,

    required  this.createdAt,

     this.rotatedAt,

     this.revokedAt,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'account_id',
    required: true,
    includeIfNull: false,
  )


  final String accountId;



  @JsonKey(
    
    name: r'provider',
    required: true,
    includeIfNull: false,
  )


  final ByokProvider provider;



  @JsonKey(
    
    name: r'provider_display_name',
    required: true,
    includeIfNull: false,
  )


  final String providerDisplayName;



  @JsonKey(
    
    name: r'label',
    required: true,
    includeIfNull: false,
  )


  final String label;



  @JsonKey(
    
    name: r'base_url',
    required: false,
    includeIfNull: false,
  )


  final String? baseUrl;



  @JsonKey(
    
    name: r'routing_plane',
    required: true,
    includeIfNull: false,
  )


  final InferenceRoutingPlane routingPlane;



  @JsonKey(
    
    name: r'fingerprint',
    required: true,
    includeIfNull: false,
  )


  final String fingerprint;



  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final ByokKeyStatus status;



  @JsonKey(
    
    name: r'version',
    required: true,
    includeIfNull: false,
  )


  final int version;



  @JsonKey(
    
    name: r'created_by',
    required: false,
    includeIfNull: false,
  )


  final String? createdBy;



  @JsonKey(
    
    name: r'created_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime createdAt;



  @JsonKey(
    
    name: r'rotated_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? rotatedAt;



  @JsonKey(
    
    name: r'revoked_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? revokedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is TeamByokKey &&
      other.id == id &&
      other.accountId == accountId &&
      other.provider == provider &&
      other.providerDisplayName == providerDisplayName &&
      other.label == label &&
      other.baseUrl == baseUrl &&
      other.routingPlane == routingPlane &&
      other.fingerprint == fingerprint &&
      other.status == status &&
      other.version == version &&
      other.createdBy == createdBy &&
      other.createdAt == createdAt &&
      other.rotatedAt == rotatedAt &&
      other.revokedAt == revokedAt;

    @override
    int get hashCode =>
        id.hashCode +
        accountId.hashCode +
        provider.hashCode +
        providerDisplayName.hashCode +
        label.hashCode +
        baseUrl.hashCode +
        routingPlane.hashCode +
        fingerprint.hashCode +
        status.hashCode +
        version.hashCode +
        createdBy.hashCode +
        createdAt.hashCode +
        rotatedAt.hashCode +
        revokedAt.hashCode;

  factory TeamByokKey.fromJson(Map<String, dynamic> json) => _$TeamByokKeyFromJson(json);

  Map<String, dynamic> toJson() => _$TeamByokKeyToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


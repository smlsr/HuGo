//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/oidc_provider_preset.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'linked_auth_method.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class LinkedAuthMethod {
  /// Returns a new [LinkedAuthMethod] instance.
  LinkedAuthMethod({

    required  this.id,

    required  this.idp,

    required  this.providerPreset,

    required  this.email,

    required  this.verified,

    required  this.linkedAt,

     this.lastUsedAt,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'idp',
    required: true,
    includeIfNull: false,
  )


  final String idp;



  @JsonKey(
    
    name: r'provider_preset',
    required: true,
    includeIfNull: false,
  )


  final OidcProviderPreset providerPreset;



  @JsonKey(
    
    name: r'email',
    required: true,
    includeIfNull: false,
  )


  final String email;



  @JsonKey(
    
    name: r'verified',
    required: true,
    includeIfNull: false,
  )


  final bool verified;



  @JsonKey(
    
    name: r'linked_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime linkedAt;



  @JsonKey(
    
    name: r'last_used_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? lastUsedAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is LinkedAuthMethod &&
      other.id == id &&
      other.idp == idp &&
      other.providerPreset == providerPreset &&
      other.email == email &&
      other.verified == verified &&
      other.linkedAt == linkedAt &&
      other.lastUsedAt == lastUsedAt;

    @override
    int get hashCode =>
        id.hashCode +
        idp.hashCode +
        providerPreset.hashCode +
        email.hashCode +
        verified.hashCode +
        linkedAt.hashCode +
        lastUsedAt.hashCode;

  factory LinkedAuthMethod.fromJson(Map<String, dynamic> json) => _$LinkedAuthMethodFromJson(json);

  Map<String, dynamic> toJson() => _$LinkedAuthMethodToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


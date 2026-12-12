//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/credential_scope.dart';
import 'package:hugo_api/src/model/credential_kind.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'credential.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class Credential {
  /// Returns a new [Credential] instance.
  Credential({

    required  this.id,

    required  this.scope,

     this.ownerUserId,

    required  this.name,

    required  this.kind,

    required  this.sitePatterns,

     this.usernameHint,

    required  this.keyVersion,

    required  this.allowedTools,

    required  this.allowedBotIds,

    required  this.createdBy,

     this.rotatedAt,

     this.lastUsedAt,

     this.revokedAt,

    required  this.version,

    required  this.createdAt,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'scope',
    required: true,
    includeIfNull: false,
  )


  final CredentialScope scope;



  @JsonKey(
    
    name: r'owner_user_id',
    required: false,
    includeIfNull: false,
  )


  final String? ownerUserId;



  @JsonKey(
    
    name: r'name',
    required: true,
    includeIfNull: false,
  )


  final String name;



  @JsonKey(
    
    name: r'kind',
    required: true,
    includeIfNull: false,
  )


  final CredentialKind kind;



  @JsonKey(
    
    name: r'site_patterns',
    required: true,
    includeIfNull: false,
  )


  final List<String> sitePatterns;



  @JsonKey(
    
    name: r'username_hint',
    required: false,
    includeIfNull: false,
  )


  final String? usernameHint;



  @JsonKey(
    
    name: r'key_version',
    required: true,
    includeIfNull: false,
  )


  final String keyVersion;



  @JsonKey(
    
    name: r'allowed_tools',
    required: true,
    includeIfNull: false,
  )


  final List<String> allowedTools;



  @JsonKey(
    
    name: r'allowed_bot_ids',
    required: true,
    includeIfNull: false,
  )


  final List<String> allowedBotIds;



  @JsonKey(
    
    name: r'created_by',
    required: true,
    includeIfNull: false,
  )


  final String createdBy;



  @JsonKey(
    
    name: r'rotated_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? rotatedAt;



  @JsonKey(
    
    name: r'last_used_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? lastUsedAt;



  @JsonKey(
    
    name: r'revoked_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? revokedAt;



          // minimum: 1
  @JsonKey(
    
    name: r'version',
    required: true,
    includeIfNull: false,
  )


  final int version;



  @JsonKey(
    
    name: r'created_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime createdAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is Credential &&
      other.id == id &&
      other.scope == scope &&
      other.ownerUserId == ownerUserId &&
      other.name == name &&
      other.kind == kind &&
      other.sitePatterns == sitePatterns &&
      other.usernameHint == usernameHint &&
      other.keyVersion == keyVersion &&
      other.allowedTools == allowedTools &&
      other.allowedBotIds == allowedBotIds &&
      other.createdBy == createdBy &&
      other.rotatedAt == rotatedAt &&
      other.lastUsedAt == lastUsedAt &&
      other.revokedAt == revokedAt &&
      other.version == version &&
      other.createdAt == createdAt;

    @override
    int get hashCode =>
        id.hashCode +
        scope.hashCode +
        ownerUserId.hashCode +
        name.hashCode +
        kind.hashCode +
        sitePatterns.hashCode +
        usernameHint.hashCode +
        keyVersion.hashCode +
        allowedTools.hashCode +
        allowedBotIds.hashCode +
        createdBy.hashCode +
        rotatedAt.hashCode +
        lastUsedAt.hashCode +
        revokedAt.hashCode +
        version.hashCode +
        createdAt.hashCode;

  factory Credential.fromJson(Map<String, dynamic> json) => _$CredentialFromJson(json);

  Map<String, dynamic> toJson() => _$CredentialToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


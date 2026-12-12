//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'api_key_created.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ApiKeyCreated {
  /// Returns a new [ApiKeyCreated] instance.
  ApiKeyCreated({

    required  this.id,

    required  this.name,

    required  this.scopes,

     this.key,

     this.lastUsedAt,

     this.revokedAt,

    required  this.createdAt,
  });

      /// Canonical ULID of the API key.
  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



      /// Human-readable label for the API key.
  @JsonKey(
    
    name: r'name',
    required: true,
    includeIfNull: false,
  )


  final String name;



      /// Canonical `obj:act` Casbin scopes granted to this key.
  @JsonKey(
    
    name: r'scopes',
    required: true,
    includeIfNull: false,
  )


  final List<String> scopes;



      /// Plaintext `hugo_sk_…` secret returned once upon creation; only its SHA-256 hash is stored at rest.
  @JsonKey(
    
    name: r'key',
    required: false,
    includeIfNull: false,
  )


  final String? key;



      /// Timestamp of the most recent authenticated request using this key.
  @JsonKey(
    
    name: r'last_used_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? lastUsedAt;



      /// Timestamp when this key was revoked, if revoked.
  @JsonKey(
    
    name: r'revoked_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? revokedAt;



      /// Creation timestamp.
  @JsonKey(
    
    name: r'created_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime createdAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ApiKeyCreated &&
      other.id == id &&
      other.name == name &&
      other.scopes == scopes &&
      other.key == key &&
      other.lastUsedAt == lastUsedAt &&
      other.revokedAt == revokedAt &&
      other.createdAt == createdAt;

    @override
    int get hashCode =>
        id.hashCode +
        name.hashCode +
        scopes.hashCode +
        key.hashCode +
        lastUsedAt.hashCode +
        revokedAt.hashCode +
        createdAt.hashCode;

  factory ApiKeyCreated.fromJson(Map<String, dynamic> json) => _$ApiKeyCreatedFromJson(json);

  Map<String, dynamic> toJson() => _$ApiKeyCreatedToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


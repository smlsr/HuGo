//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'api_key.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ApiKey {
  /// Returns a new [ApiKey] instance.
  ApiKey({

     this.id,

     this.name,

     this.scopes,

     this.lastUsedAt,

     this.revokedAt,

     this.createdAt,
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
    
    name: r'scopes',
    required: false,
    includeIfNull: false,
  )


  final Object? scopes;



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



  @JsonKey(
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ApiKey &&
      other.id == id &&
      other.name == name &&
      other.scopes == scopes &&
      other.lastUsedAt == lastUsedAt &&
      other.revokedAt == revokedAt &&
      other.createdAt == createdAt;

    @override
    int get hashCode =>
        id.hashCode +
        name.hashCode +
        (scopes == null ? 0 : scopes.hashCode) +
        lastUsedAt.hashCode +
        revokedAt.hashCode +
        createdAt.hashCode;

  factory ApiKey.fromJson(Map<String, dynamic> json) => _$ApiKeyFromJson(json);

  Map<String, dynamic> toJson() => _$ApiKeyToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


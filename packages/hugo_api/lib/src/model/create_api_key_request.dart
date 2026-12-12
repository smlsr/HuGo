//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'create_api_key_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class CreateApiKeyRequest {
  /// Returns a new [CreateApiKeyRequest] instance.
  CreateApiKeyRequest({

     this.name,

     this.scopes,
  });

      /// Human-readable label for the API key (1 to 120 characters).
  @JsonKey(
    
    name: r'name',
    required: false,
    includeIfNull: false,
  )


  final String? name;



      /// Requested Casbin scopes (`obj:act` or `obj act`), validated against the Casbin matrix and capped by the creator's permissions.
  @JsonKey(
    
    name: r'scopes',
    required: false,
    includeIfNull: false,
  )


  final List<String>? scopes;





    @override
    bool operator ==(Object other) => identical(this, other) || other is CreateApiKeyRequest &&
      other.name == name &&
      other.scopes == scopes;

    @override
    int get hashCode =>
        name.hashCode +
        scopes.hashCode;

  factory CreateApiKeyRequest.fromJson(Map<String, dynamic> json) => _$CreateApiKeyRequestFromJson(json);

  Map<String, dynamic> toJson() => _$CreateApiKeyRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


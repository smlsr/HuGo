//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/credential_scope.dart';
import 'package:hugo_api/src/model/credential_kind.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'create_credential_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class CreateCredentialRequest {
  /// Returns a new [CreateCredentialRequest] instance.
  CreateCredentialRequest({

    required  this.name,

     this.scope,

    required  this.kind,

     this.sitePatterns,

     this.usernameHint,

     this.allowedTools,

     this.allowedBotIds,

    required  this.payload,
  });

  @JsonKey(
    
    name: r'name',
    required: true,
    includeIfNull: false,
  )


  final String name;



  @JsonKey(
    
    name: r'scope',
    required: false,
    includeIfNull: false,
  )


  final CredentialScope? scope;



  @JsonKey(
    
    name: r'kind',
    required: true,
    includeIfNull: false,
  )


  final CredentialKind kind;



  @JsonKey(
    
    name: r'site_patterns',
    required: false,
    includeIfNull: false,
  )


  final List<String>? sitePatterns;



  @JsonKey(
    
    name: r'username_hint',
    required: false,
    includeIfNull: false,
  )


  final String? usernameHint;



  @JsonKey(
    
    name: r'allowed_tools',
    required: false,
    includeIfNull: false,
  )


  final List<String>? allowedTools;



  @JsonKey(
    
    name: r'allowed_bot_ids',
    required: false,
    includeIfNull: false,
  )


  final List<String>? allowedBotIds;



      /// Write-only secret key/value pairs sealed with a fresh AES-256-GCM DEK; never returned by any HTTP response, error, event, or log.
  @JsonKey(
    
    name: r'payload',
    required: true,
    includeIfNull: false,
  )


  final Map<String, String> payload;





    @override
    bool operator ==(Object other) => identical(this, other) || other is CreateCredentialRequest &&
      other.name == name &&
      other.scope == scope &&
      other.kind == kind &&
      other.sitePatterns == sitePatterns &&
      other.usernameHint == usernameHint &&
      other.allowedTools == allowedTools &&
      other.allowedBotIds == allowedBotIds &&
      other.payload == payload;

    @override
    int get hashCode =>
        name.hashCode +
        scope.hashCode +
        kind.hashCode +
        sitePatterns.hashCode +
        usernameHint.hashCode +
        allowedTools.hashCode +
        allowedBotIds.hashCode +
        payload.hashCode;

  factory CreateCredentialRequest.fromJson(Map<String, dynamic> json) => _$CreateCredentialRequestFromJson(json);

  Map<String, dynamic> toJson() => _$CreateCredentialRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


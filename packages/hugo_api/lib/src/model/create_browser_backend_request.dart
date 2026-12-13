//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/browser_backend_kind.dart';
import 'package:hugo_api/src/model/browser_runs_on.dart';
import 'package:hugo_api/src/model/browser_credential_source.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'create_browser_backend_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class CreateBrowserBackendRequest {
  /// Returns a new [CreateBrowserBackendRequest] instance.
  CreateBrowserBackendRequest({

     this.id,

    required  this.name,

    required  this.kind,

     this.runsOn,

     this.enabled,

     this.endpointUrl,

     this.config,

     this.credentialSource,

     this.secretRef,

     this.secret,
  });

  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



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


  final BrowserBackendKind kind;



  @JsonKey(
    
    name: r'runs_on',
    required: false,
    includeIfNull: false,
  )


  final BrowserRunsOn? runsOn;



  @JsonKey(
    
    name: r'enabled',
    required: false,
    includeIfNull: false,
  )


  final bool? enabled;



  @JsonKey(
    
    name: r'endpoint_url',
    required: false,
    includeIfNull: false,
  )


  final String? endpointUrl;



  @JsonKey(
    
    name: r'config',
    required: false,
    includeIfNull: false,
  )


  final Map<String, Object?>? config;



  @JsonKey(
    
    name: r'credential_source',
    required: false,
    includeIfNull: false,
  )


  final BrowserCredentialSource? credentialSource;



  @JsonKey(
    
    name: r'secret_ref',
    required: false,
    includeIfNull: false,
  )


  final String? secretRef;



      /// Optional write-only BYOK provider secret encrypted via KMS on write and never returned.
  @JsonKey(
    
    name: r'secret',
    required: false,
    includeIfNull: false,
  )


  final String? secret;





    @override
    bool operator ==(Object other) => identical(this, other) || other is CreateBrowserBackendRequest &&
      other.id == id &&
      other.name == name &&
      other.kind == kind &&
      other.runsOn == runsOn &&
      other.enabled == enabled &&
      other.endpointUrl == endpointUrl &&
      other.config == config &&
      other.credentialSource == credentialSource &&
      other.secretRef == secretRef &&
      other.secret == secret;

    @override
    int get hashCode =>
        id.hashCode +
        name.hashCode +
        kind.hashCode +
        runsOn.hashCode +
        enabled.hashCode +
        endpointUrl.hashCode +
        config.hashCode +
        credentialSource.hashCode +
        secretRef.hashCode +
        secret.hashCode;

  factory CreateBrowserBackendRequest.fromJson(Map<String, dynamic> json) => _$CreateBrowserBackendRequestFromJson(json);

  Map<String, dynamic> toJson() => _$CreateBrowserBackendRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


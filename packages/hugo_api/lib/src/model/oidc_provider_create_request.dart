//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'oidc_provider_create_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class OidcProviderCreateRequest {
  /// Returns a new [OidcProviderCreateRequest] instance.
  OidcProviderCreateRequest({

     this.idp,

     this.issuer,

     this.clientId,

     this.redirectUris,

     this.secretRef,

     this.enabled,
  });

      /// Short lowercase provider slug (`^[a-z][a-z0-9-]{0,31}$`).
  @JsonKey(
    
    name: r'idp',
    required: false,
    includeIfNull: false,
  )


  final String? idp;



      /// Absolute http(s) OIDC issuer URL.
  @JsonKey(
    
    name: r'issuer',
    required: false,
    includeIfNull: false,
  )


  final String? issuer;



      /// OIDC relying-party client identifier.
  @JsonKey(
    
    name: r'client_id',
    required: false,
    includeIfNull: false,
  )


  final String? clientId;



      /// Allowed OAuth/OIDC callback redirect URIs.
  @JsonKey(
    
    name: r'redirect_uris',
    required: false,
    includeIfNull: false,
  )


  final List<String>? redirectUris;



      /// Optional secret reference (`env:`, `gsm:`, or `keychain:` scheme only; empty for public PKCE clients). Never returned or logged.
  @JsonKey(
    
    name: r'secret_ref',
    required: false,
    includeIfNull: false,
  )


  final String? secretRef;



      /// Whether the provider is enabled for sign-in (at most one enabled record per `idp` per account).
  @JsonKey(
    
    name: r'enabled',
    required: false,
    includeIfNull: false,
  )


  final bool? enabled;





    @override
    bool operator ==(Object other) => identical(this, other) || other is OidcProviderCreateRequest &&
      other.idp == idp &&
      other.issuer == issuer &&
      other.clientId == clientId &&
      other.redirectUris == redirectUris &&
      other.secretRef == secretRef &&
      other.enabled == enabled;

    @override
    int get hashCode =>
        idp.hashCode +
        issuer.hashCode +
        clientId.hashCode +
        redirectUris.hashCode +
        secretRef.hashCode +
        enabled.hashCode;

  factory OidcProviderCreateRequest.fromJson(Map<String, dynamic> json) => _$OidcProviderCreateRequestFromJson(json);

  Map<String, dynamic> toJson() => _$OidcProviderCreateRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


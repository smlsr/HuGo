//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'oidc_provider.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class OidcProvider {
  /// Returns a new [OidcProvider] instance.
  OidcProvider({

     this.id,

     this.idp,

     this.issuer,

     this.clientId,

     this.redirectUris,

     this.enabled,
  });

      /// Canonical OIDC provider ULID.
  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



      /// Short lowercase provider slug (`^[a-z][a-z0-9-]{0,31}$`, e.g. `okta`, `entra`, `fake`).
  @JsonKey(
    
    name: r'idp',
    required: false,
    includeIfNull: false,
  )


  final String? idp;



      /// OIDC issuer URL.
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



  @JsonKey(
    
    name: r'redirect_uris',
    required: false,
    includeIfNull: false,
  )


  final Object? redirectUris;



      /// Whether this provider is enabled for sign-in (at most one enabled provider per `idp` per account).
  @JsonKey(
    
    name: r'enabled',
    required: false,
    includeIfNull: false,
  )


  final bool? enabled;





    @override
    bool operator ==(Object other) => identical(this, other) || other is OidcProvider &&
      other.id == id &&
      other.idp == idp &&
      other.issuer == issuer &&
      other.clientId == clientId &&
      other.redirectUris == redirectUris &&
      other.enabled == enabled;

    @override
    int get hashCode =>
        id.hashCode +
        idp.hashCode +
        issuer.hashCode +
        clientId.hashCode +
        (redirectUris == null ? 0 : redirectUris.hashCode) +
        enabled.hashCode;

  factory OidcProvider.fromJson(Map<String, dynamic> json) => _$OidcProviderFromJson(json);

  Map<String, dynamic> toJson() => _$OidcProviderToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


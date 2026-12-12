//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'oidc_provider_test_result.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class OidcProviderTestResult {
  /// Returns a new [OidcProviderTestResult] instance.
  OidcProviderTestResult({

     this.id,

     this.idp,

     this.issuer,

     this.clientId,

     this.redirectUris,

     this.enabled,

     this.reachable,

     this.discoveryReachable,

     this.jwksReachable,

     this.checkedAt,

     this.latencyMs,
  });

      /// Canonical OIDC provider ULID.
  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



      /// Short lowercase provider slug.
  @JsonKey(
    
    name: r'idp',
    required: false,
    includeIfNull: false,
  )


  final String? idp;



      /// Probed OIDC issuer URL.
  @JsonKey(
    
    name: r'issuer',
    required: false,
    includeIfNull: false,
  )


  final String? issuer;



      /// Configured OIDC relying-party client identifier.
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



      /// Whether this provider is currently enabled for sign-in.
  @JsonKey(
    
    name: r'enabled',
    required: false,
    includeIfNull: false,
  )


  final bool? enabled;



      /// True when both OIDC discovery and JWKS endpoints answered cleanly within the 5s probe timeout.
  @JsonKey(
    
    name: r'reachable',
    required: false,
    includeIfNull: false,
  )


  final bool? reachable;



      /// True when `/.well-known/openid-configuration` returned a valid discovery document matching the issuer.
  @JsonKey(
    
    name: r'discovery_reachable',
    required: false,
    includeIfNull: false,
  )


  final bool? discoveryReachable;



      /// True when the discovered `jwks_uri` returned a valid JSON Web Key Set.
  @JsonKey(
    
    name: r'jwks_reachable',
    required: false,
    includeIfNull: false,
  )


  final bool? jwksReachable;



      /// UTC RFC 3339 timestamp when the issuer probe completed.
  @JsonKey(
    
    name: r'checked_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? checkedAt;



      /// End-to-end issuer discovery and JWKS probe duration in milliseconds.
  @JsonKey(
    
    name: r'latency_ms',
    required: false,
    includeIfNull: false,
  )


  final int? latencyMs;





    @override
    bool operator ==(Object other) => identical(this, other) || other is OidcProviderTestResult &&
      other.id == id &&
      other.idp == idp &&
      other.issuer == issuer &&
      other.clientId == clientId &&
      other.redirectUris == redirectUris &&
      other.enabled == enabled &&
      other.reachable == reachable &&
      other.discoveryReachable == discoveryReachable &&
      other.jwksReachable == jwksReachable &&
      other.checkedAt == checkedAt &&
      other.latencyMs == latencyMs;

    @override
    int get hashCode =>
        id.hashCode +
        idp.hashCode +
        issuer.hashCode +
        clientId.hashCode +
        (redirectUris == null ? 0 : redirectUris.hashCode) +
        enabled.hashCode +
        reachable.hashCode +
        discoveryReachable.hashCode +
        jwksReachable.hashCode +
        checkedAt.hashCode +
        latencyMs.hashCode;

  factory OidcProviderTestResult.fromJson(Map<String, dynamic> json) => _$OidcProviderTestResultFromJson(json);

  Map<String, dynamic> toJson() => _$OidcProviderTestResultToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/oidc_provider_preset.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'public_auth_provider.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PublicAuthProvider {
  /// Returns a new [PublicAuthProvider] instance.
  PublicAuthProvider({

    required  this.idp,

    required  this.displayName,

    required  this.providerPreset,

    required  this.jitProvision,

    required  this.startUrl,
  });

      /// Configured provider slug (e.g. `google`, `fake`, `okta`).
  @JsonKey(
    
    name: r'idp',
    required: true,
    includeIfNull: false,
  )


  final String idp;



      /// Button label shown on the login screen.
  @JsonKey(
    
    name: r'display_name',
    required: true,
    includeIfNull: false,
  )


  final String displayName;



  @JsonKey(
    
    name: r'provider_preset',
    required: true,
    includeIfNull: false,
  )


  final OidcProviderPreset providerPreset;



      /// Whether verified-email sign-in creates a personal account when none exists.
  @JsonKey(
    
    name: r'jit_provision',
    required: true,
    includeIfNull: false,
  )


  final bool jitProvision;



      /// Relative browser start path (e.g. `/api/v1/auth/sso/start?idp=google`).
  @JsonKey(
    
    name: r'start_url',
    required: true,
    includeIfNull: false,
  )


  final String startUrl;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PublicAuthProvider &&
      other.idp == idp &&
      other.displayName == displayName &&
      other.providerPreset == providerPreset &&
      other.jitProvision == jitProvision &&
      other.startUrl == startUrl;

    @override
    int get hashCode =>
        idp.hashCode +
        displayName.hashCode +
        providerPreset.hashCode +
        jitProvision.hashCode +
        startUrl.hashCode;

  factory PublicAuthProvider.fromJson(Map<String, dynamic> json) => _$PublicAuthProviderFromJson(json);

  Map<String, dynamic> toJson() => _$PublicAuthProviderToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


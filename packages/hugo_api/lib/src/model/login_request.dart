//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'login_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class LoginRequest {
  /// Returns a new [LoginRequest] instance.
  LoginRequest({

     this.authType,

     this.idp,

     this.idToken,

     this.nonce,

     this.token,
  });

      /// Authentication mode (`sso` for OIDC `id_token` exchange; `test` for `hugo dev token` exchange in `local`, `ci`, and `dev` only).
  @JsonKey(
    
    name: r'auth_type',
    required: false,
    includeIfNull: false,
  )


  final LoginRequestAuthTypeEnum? authType;



      /// Configured OIDC identity provider slug (required when `auth_type` is `sso`, e.g. `fake`, `okta`, `entra`).
  @JsonKey(
    
    name: r'idp',
    required: false,
    includeIfNull: false,
  )


  final String? idp;



      /// OIDC ID token issued by the identity provider (required when `auth_type` is `sso`).
  @JsonKey(
    
    name: r'id_token',
    required: false,
    includeIfNull: false,
  )


  final String? idToken;



      /// Optional OIDC nonce bound to the `id_token` when `auth_type` is `sso`.
  @JsonKey(
    
    name: r'nonce',
    required: false,
    includeIfNull: false,
  )


  final String? nonce;



      /// Test session JWT minted by `hugo dev token` (required when `auth_type` is `test`; accepted in `local`, `ci`, and `dev` only).
  @JsonKey(
    
    name: r'token',
    required: false,
    includeIfNull: false,
  )


  final String? token;





    @override
    bool operator ==(Object other) => identical(this, other) || other is LoginRequest &&
      other.authType == authType &&
      other.idp == idp &&
      other.idToken == idToken &&
      other.nonce == nonce &&
      other.token == token;

    @override
    int get hashCode =>
        authType.hashCode +
        idp.hashCode +
        idToken.hashCode +
        nonce.hashCode +
        token.hashCode;

  factory LoginRequest.fromJson(Map<String, dynamic> json) => _$LoginRequestFromJson(json);

  Map<String, dynamic> toJson() => _$LoginRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

/// Authentication mode (`sso` for OIDC `id_token` exchange; `test` for `hugo dev token` exchange in `local`, `ci`, and `dev` only).
enum LoginRequestAuthTypeEnum {
@JsonValue(r'sso')
sso(r'sso'),
@JsonValue(r'test')
test(r'test');

const LoginRequestAuthTypeEnum(this.value);

final String value;

@override
String toString() => value;
}



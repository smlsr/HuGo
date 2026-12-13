//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'app_auth_handoff_exchange_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class AppAuthHandoffExchangeRequest {
  /// Returns a new [AppAuthHandoffExchangeRequest] instance.
  AppAuthHandoffExchangeRequest({

    required  this.handoffId,

    required  this.exchangeCode,

    required  this.codeVerifier,

    required  this.state,

    required  this.handoffKey,
  });

  @JsonKey(
    
    name: r'handoff_id',
    required: true,
    includeIfNull: false,
  )


  final String handoffId;



      /// Single-use `exchange_code` from loopback POST/deep-link or `manual_code` from fallback UI.
  @JsonKey(
    
    name: r'exchange_code',
    required: true,
    includeIfNull: false,
  )


  final String exchangeCode;



      /// Original PKCE S256 verifier matching the handoff's stored `code_challenge`.
  @JsonKey(
    
    name: r'code_verifier',
    required: true,
    includeIfNull: false,
  )


  final String codeVerifier;



      /// Original client-generated correlation `state` verified in constant time against `auth_handoffs.state`.
  @JsonKey(
    
    name: r'state',
    required: true,
    includeIfNull: false,
  )


  final String state;



      /// Original 256-bit client `handoff_key` verified in constant time via `sha256(handoff_key) == auth_handoffs.handoff_key_hash`.
  @JsonKey(
    
    name: r'handoff_key',
    required: true,
    includeIfNull: false,
  )


  final String handoffKey;





    @override
    bool operator ==(Object other) => identical(this, other) || other is AppAuthHandoffExchangeRequest &&
      other.handoffId == handoffId &&
      other.exchangeCode == exchangeCode &&
      other.codeVerifier == codeVerifier &&
      other.state == state &&
      other.handoffKey == handoffKey;

    @override
    int get hashCode =>
        handoffId.hashCode +
        exchangeCode.hashCode +
        codeVerifier.hashCode +
        state.hashCode +
        handoffKey.hashCode;

  factory AppAuthHandoffExchangeRequest.fromJson(Map<String, dynamic> json) => _$AppAuthHandoffExchangeRequestFromJson(json);

  Map<String, dynamic> toJson() => _$AppAuthHandoffExchangeRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


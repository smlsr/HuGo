//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/app_auth_callback_mode.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'app_auth_handoff_complete_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class AppAuthHandoffCompleteResponse {
  /// Returns a new [AppAuthHandoffCompleteResponse] instance.
  AppAuthHandoffCompleteResponse({

    required  this.handoffId,

    required  this.callbackMode,

     this.loopbackPort,

     this.callbackUrl,

    required  this.exchangeCode,

    required  this.manualCode,

    required  this.state,

    required  this.expiresAt,
  });

  @JsonKey(
    
    name: r'handoff_id',
    required: true,
    includeIfNull: false,
  )


  final String handoffId;



  @JsonKey(
    
    name: r'callback_mode',
    required: true,
    includeIfNull: false,
  )


  final AppAuthCallbackMode callbackMode;



      /// Validated ephemeral loopback port on `127.0.0.1` when `callback_mode` is `loopback_post`.
          // minimum: 1024
          // maximum: 65535
  @JsonKey(
    
    name: r'loopback_port',
    required: false,
    includeIfNull: false,
  )


  final int? loopbackPort;



      /// Validated client loopback POST or deep-link callback URL.
  @JsonKey(
    
    name: r'callback_url',
    required: false,
    includeIfNull: false,
  )


  final String? callbackUrl;



      /// Single-use opaque exchange code (120s TTL, stored SHA-256 hashed in `auth_handoffs.exchange_code_hash`) delivered to the client for PKCE exchange.
  @JsonKey(
    
    name: r'exchange_code',
    required: true,
    includeIfNull: false,
  )


  final String exchangeCode;



      /// Human-copyable single-use fallback code (stored SHA-256 hashed in `auth_handoffs.manual_code_hash`) when loopback POST is blocked.
  @JsonKey(
    
    name: r'manual_code',
    required: true,
    includeIfNull: false,
  )


  final String manualCode;



      /// Non-secret client-supplied correlation `state` echoed from `auth_handoffs.state` for local validation.
  @JsonKey(
    
    name: r'state',
    required: true,
    includeIfNull: false,
  )


  final String state;



  @JsonKey(
    
    name: r'expires_at',
    required: true,
    includeIfNull: false,
  )


  final DateTime expiresAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is AppAuthHandoffCompleteResponse &&
      other.handoffId == handoffId &&
      other.callbackMode == callbackMode &&
      other.loopbackPort == loopbackPort &&
      other.callbackUrl == callbackUrl &&
      other.exchangeCode == exchangeCode &&
      other.manualCode == manualCode &&
      other.state == state &&
      other.expiresAt == expiresAt;

    @override
    int get hashCode =>
        handoffId.hashCode +
        callbackMode.hashCode +
        loopbackPort.hashCode +
        callbackUrl.hashCode +
        exchangeCode.hashCode +
        manualCode.hashCode +
        state.hashCode +
        expiresAt.hashCode;

  factory AppAuthHandoffCompleteResponse.fromJson(Map<String, dynamic> json) => _$AppAuthHandoffCompleteResponseFromJson(json);

  Map<String, dynamic> toJson() => _$AppAuthHandoffCompleteResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


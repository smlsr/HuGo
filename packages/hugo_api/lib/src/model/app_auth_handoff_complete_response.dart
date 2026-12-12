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

     this.callbackUrl,

    required  this.exchangeCode,

    required  this.manualCode,

    required  this.stateKey,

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



      /// Validated client loopback POST or deep-link callback URL.
  @JsonKey(
    
    name: r'callback_url',
    required: false,
    includeIfNull: false,
  )


  final String? callbackUrl;



      /// Single-use opaque exchange code (120s TTL) delivered to the client for PKCE exchange.
  @JsonKey(
    
    name: r'exchange_code',
    required: true,
    includeIfNull: false,
  )


  final String exchangeCode;



      /// Human-copyable single-use fallback code when loopback POST is blocked.
  @JsonKey(
    
    name: r'manual_code',
    required: true,
    includeIfNull: false,
  )


  final String manualCode;



      /// Client-supplied CSRF/handoff key echoed back for local validation.
  @JsonKey(
    
    name: r'state_key',
    required: true,
    includeIfNull: false,
  )


  final String stateKey;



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
      other.callbackUrl == callbackUrl &&
      other.exchangeCode == exchangeCode &&
      other.manualCode == manualCode &&
      other.stateKey == stateKey &&
      other.expiresAt == expiresAt;

    @override
    int get hashCode =>
        handoffId.hashCode +
        callbackMode.hashCode +
        callbackUrl.hashCode +
        exchangeCode.hashCode +
        manualCode.hashCode +
        stateKey.hashCode +
        expiresAt.hashCode;

  factory AppAuthHandoffCompleteResponse.fromJson(Map<String, dynamic> json) => _$AppAuthHandoffCompleteResponseFromJson(json);

  Map<String, dynamic> toJson() => _$AppAuthHandoffCompleteResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


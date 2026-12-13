//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'sign_in_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class SignInRequest {
  /// Returns a new [SignInRequest] instance.
  SignInRequest({

     this.id,

     this.botId,

     this.computerId,

     this.site,

     this.reason,

     this.status,

     this.handoffMode,

     this.backendKind,

     this.liveViewExpiresAt,

     this.liveViewUrl,

     this.takeoverHolder,

     this.queued,

     this.commandCseq,

     this.createdAt,
  });

  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



  @JsonKey(
    
    name: r'computer_id',
    required: false,
    includeIfNull: false,
  )


  final String? computerId;



  @JsonKey(
    
    name: r'site',
    required: false,
    includeIfNull: false,
  )


  final String? site;



  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;



  @JsonKey(
    
    name: r'status',
    required: false,
    includeIfNull: false,
  )


  final String? status;



      /// CR-007 interactive takeover handoff mode.
  @JsonKey(
    
    name: r'handoff_mode',
    required: false,
    includeIfNull: false,
  )


  final SignInRequestHandoffModeEnum? handoffMode;



      /// CR-007 browser backend kind backing the sign-in session.
  @JsonKey(
    
    name: r'backend_kind',
    required: false,
    includeIfNull: false,
  )


  final SignInRequestBackendKindEnum? backendKind;



      /// UTC expiry timestamp for the short-lived Live View handoff.
  @JsonKey(
    
    name: r'live_view_expires_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? liveViewExpiresAt;



      /// Short-lived signed Live View URL populated ONLY in authenticated `takeOverSignIn` responses; never returned by `listSignInRequests`, `finishSignIn`, `cancelSignIn`, events, or logs.
  @JsonKey(
    
    name: r'live_view_url',
    required: false,
    includeIfNull: false,
  )


  final String? liveViewUrl;



      /// Authenticated actor holding the active takeover lease, if any.
  @JsonKey(
    
    name: r'takeover_holder',
    required: false,
    includeIfNull: false,
  )


  final String? takeoverHolder;



      /// True when the target bot was offline and the command was durably enqueued.
  @JsonKey(
    
    name: r'queued',
    required: false,
    includeIfNull: false,
  )


  final bool? queued;



      /// Monotonic per-device command sequence number assigned when enqueued.
  @JsonKey(
    
    name: r'command_cseq',
    required: false,
    includeIfNull: false,
  )


  final int? commandCseq;



  @JsonKey(
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is SignInRequest &&
      other.id == id &&
      other.botId == botId &&
      other.computerId == computerId &&
      other.site == site &&
      other.reason == reason &&
      other.status == status &&
      other.handoffMode == handoffMode &&
      other.backendKind == backendKind &&
      other.liveViewExpiresAt == liveViewExpiresAt &&
      other.liveViewUrl == liveViewUrl &&
      other.takeoverHolder == takeoverHolder &&
      other.queued == queued &&
      other.commandCseq == commandCseq &&
      other.createdAt == createdAt;

    @override
    int get hashCode =>
        id.hashCode +
        botId.hashCode +
        computerId.hashCode +
        site.hashCode +
        reason.hashCode +
        status.hashCode +
        handoffMode.hashCode +
        backendKind.hashCode +
        liveViewExpiresAt.hashCode +
        liveViewUrl.hashCode +
        takeoverHolder.hashCode +
        queued.hashCode +
        commandCseq.hashCode +
        createdAt.hashCode;

  factory SignInRequest.fromJson(Map<String, dynamic> json) => _$SignInRequestFromJson(json);

  Map<String, dynamic> toJson() => _$SignInRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

/// CR-007 interactive takeover handoff mode.
enum SignInRequestHandoffModeEnum {
@JsonValue(r'box_screencast')
boxScreencast(r'box_screencast'),
@JsonValue(r'provider_live_view')
providerLiveView(r'provider_live_view'),
@JsonValue(r'local_host_window')
localHostWindow(r'local_host_window');

const SignInRequestHandoffModeEnum(this.value);

final String value;

@override
String toString() => value;
}


/// CR-007 browser backend kind backing the sign-in session.
enum SignInRequestBackendKindEnum {
@JsonValue(r'box-chromedp')
boxChromedp(r'box-chromedp'),
@JsonValue(r'playwright-mcp')
playwrightMcp(r'playwright-mcp'),
@JsonValue(r'playwright-persistent-mcp')
playwrightPersistentMcp(r'playwright-persistent-mcp'),
@JsonValue(r'chrome-devtools-mcp')
chromeDevtoolsMcp(r'chrome-devtools-mcp'),
@JsonValue(r'browserbase-mcp')
browserbaseMcp(r'browserbase-mcp'),
@JsonValue(r'kernel-mcp')
kernelMcp(r'kernel-mcp'),
@JsonValue(r'custom-mcp-browser')
customMcpBrowser(r'custom-mcp-browser');

const SignInRequestBackendKindEnum(this.value);

final String value;

@override
String toString() => value;
}



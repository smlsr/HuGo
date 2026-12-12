//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'computer_browser_restart_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ComputerBrowserRestartResponse {
  /// Returns a new [ComputerBrowserRestartResponse] instance.
  ComputerBrowserRestartResponse({

    required  this.computerId,

     this.botId,

    required  this.restarted,

    required  this.throttled,

     this.reason,

     this.cdpEndpoint,

     this.restartedAt,

     this.nextAllowedAt,

     this.auditEventId,
  });

      /// Target companion computer identifier.
  @JsonKey(
    
    name: r'computer_id',
    required: true,
    includeIfNull: false,
  )


  final String computerId;



      /// Associated bot identifier when bound.
  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



      /// True when Chrome was restarted; false when skipped due to restart throttling.
  @JsonKey(
    
    name: r'restarted',
    required: true,
    includeIfNull: false,
  )


  final bool restarted;



      /// True when the 10-minute restart throttle prevented an immediate restart.
  @JsonKey(
    
    name: r'throttled',
    required: true,
    includeIfNull: false,
  )


  final bool throttled;



      /// Outcome reason (e.g. `restarted`, `throttled`).
  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;



      /// Loopback CDP endpoint exposed inside the companion box after restart.
  @JsonKey(
    
    name: r'cdp_endpoint',
    required: false,
    includeIfNull: false,
  )


  final String? cdpEndpoint;



      /// Timestamp when Chrome restarted.
  @JsonKey(
    
    name: r'restarted_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? restartedAt;



      /// Earliest timestamp another browser restart is allowed when throttled.
  @JsonKey(
    
    name: r'next_allowed_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? nextAllowedAt;



      /// Identifier of the hash-chained audit event recorded for this control action.
  @JsonKey(
    
    name: r'audit_event_id',
    required: false,
    includeIfNull: false,
  )


  final String? auditEventId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ComputerBrowserRestartResponse &&
      other.computerId == computerId &&
      other.botId == botId &&
      other.restarted == restarted &&
      other.throttled == throttled &&
      other.reason == reason &&
      other.cdpEndpoint == cdpEndpoint &&
      other.restartedAt == restartedAt &&
      other.nextAllowedAt == nextAllowedAt &&
      other.auditEventId == auditEventId;

    @override
    int get hashCode =>
        computerId.hashCode +
        botId.hashCode +
        restarted.hashCode +
        throttled.hashCode +
        reason.hashCode +
        cdpEndpoint.hashCode +
        restartedAt.hashCode +
        nextAllowedAt.hashCode +
        auditEventId.hashCode;

  factory ComputerBrowserRestartResponse.fromJson(Map<String, dynamic> json) => _$ComputerBrowserRestartResponseFromJson(json);

  Map<String, dynamic> toJson() => _$ComputerBrowserRestartResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


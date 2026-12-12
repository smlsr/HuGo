//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'restart_computer_browser_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class RestartComputerBrowserRequest {
  /// Returns a new [RestartComputerBrowserRequest] instance.
  RestartComputerBrowserRequest({

     this.botId,

     this.reason,

     this.force,
  });

      /// Optional bot identifier owning the Chrome profile when multiple bots share a computer.
  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



      /// Optional human-supplied reason recorded alongside the browser restart event (never secret values).
  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;



      /// Reserved flag for explicit manual restart requests; server-side restart throttling still applies.
  @JsonKey(
    
    name: r'force',
    required: false,
    includeIfNull: false,
  )


  final bool? force;





    @override
    bool operator ==(Object other) => identical(this, other) || other is RestartComputerBrowserRequest &&
      other.botId == botId &&
      other.reason == reason &&
      other.force == force;

    @override
    int get hashCode =>
        botId.hashCode +
        reason.hashCode +
        force.hashCode;

  factory RestartComputerBrowserRequest.fromJson(Map<String, dynamic> json) => _$RestartComputerBrowserRequestFromJson(json);

  Map<String, dynamic> toJson() => _$RestartComputerBrowserRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'public_connected_agents_summary.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PublicConnectedAgentsSummary {
  /// Returns a new [PublicConnectedAgentsSummary] instance.
  PublicConnectedAgentsSummary({

    required  this.hostsOnline,

    required  this.companionsOnline,

    required  this.heartbeatWindowSeconds,
  });

          // minimum: 0
  @JsonKey(
    
    name: r'hostsOnline',
    required: true,
    includeIfNull: false,
  )


  final int hostsOnline;



          // minimum: 0
  @JsonKey(
    
    name: r'companionsOnline',
    required: true,
    includeIfNull: false,
  )


  final int companionsOnline;



          // minimum: 0
  @JsonKey(
    
    name: r'heartbeatWindowSeconds',
    required: true,
    includeIfNull: false,
  )


  final int heartbeatWindowSeconds;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PublicConnectedAgentsSummary &&
      other.hostsOnline == hostsOnline &&
      other.companionsOnline == companionsOnline &&
      other.heartbeatWindowSeconds == heartbeatWindowSeconds;

    @override
    int get hashCode =>
        hostsOnline.hashCode +
        companionsOnline.hashCode +
        heartbeatWindowSeconds.hashCode;

  factory PublicConnectedAgentsSummary.fromJson(Map<String, dynamic> json) => _$PublicConnectedAgentsSummaryFromJson(json);

  Map<String, dynamic> toJson() => _$PublicConnectedAgentsSummaryToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


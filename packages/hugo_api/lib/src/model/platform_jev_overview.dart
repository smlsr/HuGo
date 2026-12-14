//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/jev_routing_profile.dart';
import 'package:hugo_api/src/model/jev_dip_metrics_summary.dart';
import 'package:hugo_api/src/model/platform_jev_settings.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'platform_jev_overview.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PlatformJevOverview {
  /// Returns a new [PlatformJevOverview] instance.
  PlatformJevOverview({

    required  this.settings,

    required  this.metrics,

    required  this.classifierCandidates,

    required  this.profiles,
  });

  @JsonKey(
    
    name: r'settings',
    required: true,
    includeIfNull: false,
  )


  final PlatformJevSettings settings;



  @JsonKey(
    
    name: r'metrics',
    required: true,
    includeIfNull: false,
  )


  final JevDipMetricsSummary metrics;



  @JsonKey(
    
    name: r'classifier_candidates',
    required: true,
    includeIfNull: false,
  )


  final List<String> classifierCandidates;



  @JsonKey(
    
    name: r'profiles',
    required: true,
    includeIfNull: false,
  )


  final List<JevRoutingProfile> profiles;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PlatformJevOverview &&
      other.settings == settings &&
      other.metrics == metrics &&
      other.classifierCandidates == classifierCandidates &&
      other.profiles == profiles;

    @override
    int get hashCode =>
        settings.hashCode +
        metrics.hashCode +
        classifierCandidates.hashCode +
        profiles.hashCode;

  factory PlatformJevOverview.fromJson(Map<String, dynamic> json) => _$PlatformJevOverviewFromJson(json);

  Map<String, dynamic> toJson() => _$PlatformJevOverviewToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


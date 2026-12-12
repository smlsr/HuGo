//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/public_cloud_overall_status.dart';
import 'package:hugo_api/src/model/public_service_status.dart';
import 'package:hugo_api/src/model/public_corpus_info.dart';
import 'package:hugo_api/src/model/public_connected_agents_summary.dart';
import 'package:hugo_api/src/model/public_probed_summary.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'public_cloud_status.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PublicCloudStatus {
  /// Returns a new [PublicCloudStatus] instance.
  PublicCloudStatus({

    required  this.status,

    required  this.allUp,

    required  this.allVersionMatch,

    required  this.version,

    required  this.baseVersion,

    required  this.build,

    required  this.shortHash,

    required  this.builtAt,

    required  this.probedSummary,

    required  this.corpus,

    required  this.services,

    required  this.connectedAgentsSummary,
  });

  @JsonKey(
    
    name: r'status',
    required: true,
    includeIfNull: false,
  )


  final PublicCloudOverallStatus status;



  @JsonKey(
    
    name: r'allUp',
    required: true,
    includeIfNull: false,
  )


  final bool allUp;



  @JsonKey(
    
    name: r'allVersionMatch',
    required: true,
    includeIfNull: false,
  )


  final bool allVersionMatch;



  @JsonKey(
    
    name: r'version',
    required: true,
    includeIfNull: false,
  )


  final String version;



  @JsonKey(
    
    name: r'baseVersion',
    required: true,
    includeIfNull: false,
  )


  final String baseVersion;



  @JsonKey(
    
    name: r'build',
    required: true,
    includeIfNull: false,
  )


  final String build;



  @JsonKey(
    
    name: r'shortHash',
    required: true,
    includeIfNull: false,
  )


  final String shortHash;



  @JsonKey(
    
    name: r'builtAt',
    required: true,
    includeIfNull: false,
  )


  final String builtAt;



  @JsonKey(
    
    name: r'probedSummary',
    required: true,
    includeIfNull: false,
  )


  final PublicProbedSummary probedSummary;



  @JsonKey(
    
    name: r'corpus',
    required: true,
    includeIfNull: false,
  )


  final PublicCorpusInfo corpus;



  @JsonKey(
    
    name: r'services',
    required: true,
    includeIfNull: false,
  )


  final List<PublicServiceStatus> services;



  @JsonKey(
    
    name: r'connectedAgentsSummary',
    required: true,
    includeIfNull: false,
  )


  final PublicConnectedAgentsSummary connectedAgentsSummary;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PublicCloudStatus &&
      other.status == status &&
      other.allUp == allUp &&
      other.allVersionMatch == allVersionMatch &&
      other.version == version &&
      other.baseVersion == baseVersion &&
      other.build == build &&
      other.shortHash == shortHash &&
      other.builtAt == builtAt &&
      other.probedSummary == probedSummary &&
      other.corpus == corpus &&
      other.services == services &&
      other.connectedAgentsSummary == connectedAgentsSummary;

    @override
    int get hashCode =>
        status.hashCode +
        allUp.hashCode +
        allVersionMatch.hashCode +
        version.hashCode +
        baseVersion.hashCode +
        build.hashCode +
        shortHash.hashCode +
        builtAt.hashCode +
        probedSummary.hashCode +
        corpus.hashCode +
        services.hashCode +
        connectedAgentsSummary.hashCode;

  factory PublicCloudStatus.fromJson(Map<String, dynamic> json) => _$PublicCloudStatusFromJson(json);

  Map<String, dynamic> toJson() => _$PublicCloudStatusToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


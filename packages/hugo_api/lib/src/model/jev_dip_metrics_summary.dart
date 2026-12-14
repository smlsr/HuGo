//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'jev_dip_metrics_summary.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class JevDipMetricsSummary {
  /// Returns a new [JevDipMetricsSummary] instance.
  JevDipMetricsSummary({

    required  this.totalDips,

    required  this.cloudDipsBilled,

    required  this.byokDipsBilled,

    required  this.teamByokDipsBilled,

    required  this.personalByokDipsBilled,

    required  this.totalDipRevenueMicros,
  });

  @JsonKey(
    
    name: r'total_dips',
    required: true,
    includeIfNull: false,
  )


  final int totalDips;



  @JsonKey(
    
    name: r'cloud_dips_billed',
    required: true,
    includeIfNull: false,
  )


  final int cloudDipsBilled;



  @JsonKey(
    
    name: r'byok_dips_billed',
    required: true,
    includeIfNull: false,
  )


  final int byokDipsBilled;



  @JsonKey(
    
    name: r'team_byok_dips_billed',
    required: true,
    includeIfNull: false,
  )


  final int teamByokDipsBilled;



  @JsonKey(
    
    name: r'personal_byok_dips_billed',
    required: true,
    includeIfNull: false,
  )


  final int personalByokDipsBilled;



  @JsonKey(
    
    name: r'total_dip_revenue_micros',
    required: true,
    includeIfNull: false,
  )


  final int totalDipRevenueMicros;





    @override
    bool operator ==(Object other) => identical(this, other) || other is JevDipMetricsSummary &&
      other.totalDips == totalDips &&
      other.cloudDipsBilled == cloudDipsBilled &&
      other.byokDipsBilled == byokDipsBilled &&
      other.teamByokDipsBilled == teamByokDipsBilled &&
      other.personalByokDipsBilled == personalByokDipsBilled &&
      other.totalDipRevenueMicros == totalDipRevenueMicros;

    @override
    int get hashCode =>
        totalDips.hashCode +
        cloudDipsBilled.hashCode +
        byokDipsBilled.hashCode +
        teamByokDipsBilled.hashCode +
        personalByokDipsBilled.hashCode +
        totalDipRevenueMicros.hashCode;

  factory JevDipMetricsSummary.fromJson(Map<String, dynamic> json) => _$JevDipMetricsSummaryFromJson(json);

  Map<String, dynamic> toJson() => _$JevDipMetricsSummaryToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


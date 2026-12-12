//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'public_probed_summary.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PublicProbedSummary {
  /// Returns a new [PublicProbedSummary] instance.
  PublicProbedSummary({

    required  this.total,

    required  this.up,

    required  this.degraded,

    required  this.down,

    required  this.versionMatched,
  });

          // minimum: 0
  @JsonKey(
    
    name: r'total',
    required: true,
    includeIfNull: false,
  )


  final int total;



          // minimum: 0
  @JsonKey(
    
    name: r'up',
    required: true,
    includeIfNull: false,
  )


  final int up;



          // minimum: 0
  @JsonKey(
    
    name: r'degraded',
    required: true,
    includeIfNull: false,
  )


  final int degraded;



          // minimum: 0
  @JsonKey(
    
    name: r'down',
    required: true,
    includeIfNull: false,
  )


  final int down;



          // minimum: 0
  @JsonKey(
    
    name: r'versionMatched',
    required: true,
    includeIfNull: false,
  )


  final int versionMatched;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PublicProbedSummary &&
      other.total == total &&
      other.up == up &&
      other.degraded == degraded &&
      other.down == down &&
      other.versionMatched == versionMatched;

    @override
    int get hashCode =>
        total.hashCode +
        up.hashCode +
        degraded.hashCode +
        down.hashCode +
        versionMatched.hashCode;

  factory PublicProbedSummary.fromJson(Map<String, dynamic> json) => _$PublicProbedSummaryFromJson(json);

  Map<String, dynamic> toJson() => _$PublicProbedSummaryToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'research_contradiction.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ResearchContradiction {
  /// Returns a new [ResearchContradiction] instance.
  ResearchContradiction({

    required  this.topic,

    required  this.claimA,

    required  this.sourceA,

    required  this.claimB,

    required  this.sourceB,

     this.resolution,
  });

  @JsonKey(
    
    name: r'topic',
    required: true,
    includeIfNull: false,
  )


  final String topic;



  @JsonKey(
    
    name: r'claim_a',
    required: true,
    includeIfNull: false,
  )


  final String claimA;



  @JsonKey(
    
    name: r'source_a',
    required: true,
    includeIfNull: false,
  )


  final String sourceA;



  @JsonKey(
    
    name: r'claim_b',
    required: true,
    includeIfNull: false,
  )


  final String claimB;



  @JsonKey(
    
    name: r'source_b',
    required: true,
    includeIfNull: false,
  )


  final String sourceB;



  @JsonKey(
    
    name: r'resolution',
    required: false,
    includeIfNull: false,
  )


  final String? resolution;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ResearchContradiction &&
      other.topic == topic &&
      other.claimA == claimA &&
      other.sourceA == sourceA &&
      other.claimB == claimB &&
      other.sourceB == sourceB &&
      other.resolution == resolution;

    @override
    int get hashCode =>
        topic.hashCode +
        claimA.hashCode +
        sourceA.hashCode +
        claimB.hashCode +
        sourceB.hashCode +
        resolution.hashCode;

  factory ResearchContradiction.fromJson(Map<String, dynamic> json) => _$ResearchContradictionFromJson(json);

  Map<String, dynamic> toJson() => _$ResearchContradictionToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


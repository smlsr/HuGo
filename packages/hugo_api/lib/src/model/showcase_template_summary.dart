//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/showcase_realm.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'showcase_template_summary.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ShowcaseTemplateSummary {
  /// Returns a new [ShowcaseTemplateSummary] instance.
  ShowcaseTemplateSummary({

    required  this.id,

    required  this.realm,

    required  this.rank,

    required  this.headline,

    required  this.timeTag,

    required  this.summary,

    required  this.creationModes,

    required  this.integrations,

    required  this.botCount,

    required  this.routineCount,

    required  this.gaps,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'realm',
    required: true,
    includeIfNull: false,
  )


  final ShowcaseRealm realm;



  @JsonKey(
    
    name: r'rank',
    required: true,
    includeIfNull: false,
  )


  final int rank;



  @JsonKey(
    
    name: r'headline',
    required: true,
    includeIfNull: false,
  )


  final String headline;



  @JsonKey(
    
    name: r'time_tag',
    required: true,
    includeIfNull: false,
  )


  final String timeTag;



  @JsonKey(
    
    name: r'summary',
    required: true,
    includeIfNull: false,
  )


  final String summary;



  @JsonKey(
    
    name: r'creation_modes',
    required: true,
    includeIfNull: false,
  )


  final List<String> creationModes;



  @JsonKey(
    
    name: r'integrations',
    required: true,
    includeIfNull: false,
  )


  final List<String> integrations;



  @JsonKey(
    
    name: r'bot_count',
    required: true,
    includeIfNull: false,
  )


  final int botCount;



  @JsonKey(
    
    name: r'routine_count',
    required: true,
    includeIfNull: false,
  )


  final int routineCount;



      /// GAP-REPORT ids for capabilities the use case still lacks.
  @JsonKey(
    
    name: r'gaps',
    required: true,
    includeIfNull: false,
  )


  final List<String> gaps;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ShowcaseTemplateSummary &&
      other.id == id &&
      other.realm == realm &&
      other.rank == rank &&
      other.headline == headline &&
      other.timeTag == timeTag &&
      other.summary == summary &&
      other.creationModes == creationModes &&
      other.integrations == integrations &&
      other.botCount == botCount &&
      other.routineCount == routineCount &&
      other.gaps == gaps;

    @override
    int get hashCode =>
        id.hashCode +
        realm.hashCode +
        rank.hashCode +
        headline.hashCode +
        timeTag.hashCode +
        summary.hashCode +
        creationModes.hashCode +
        integrations.hashCode +
        botCount.hashCode +
        routineCount.hashCode +
        gaps.hashCode;

  factory ShowcaseTemplateSummary.fromJson(Map<String, dynamic> json) => _$ShowcaseTemplateSummaryFromJson(json);

  Map<String, dynamic> toJson() => _$ShowcaseTemplateSummaryToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


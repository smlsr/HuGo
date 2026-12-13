//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'showcase_website_copy.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ShowcaseWebsiteCopy {
  /// Returns a new [ShowcaseWebsiteCopy] instance.
  ShowcaseWebsiteCopy({

    required  this.source_,

    required  this.timeTag,

    required  this.headline,

    required  this.ask,

    required  this.whatHugoDoes,

    required  this.humanControl,

    required  this.outcome,

    required  this.toolsUsed,
  });

  @JsonKey(
    
    name: r'source',
    required: true,
    includeIfNull: false,
  )


  final String source_;



  @JsonKey(
    
    name: r'time_tag',
    required: true,
    includeIfNull: false,
  )


  final String timeTag;



  @JsonKey(
    
    name: r'headline',
    required: true,
    includeIfNull: false,
  )


  final String headline;



  @JsonKey(
    
    name: r'ask',
    required: true,
    includeIfNull: false,
  )


  final String ask;



  @JsonKey(
    
    name: r'what_hugo_does',
    required: true,
    includeIfNull: false,
  )


  final List<String> whatHugoDoes;



  @JsonKey(
    
    name: r'human_control',
    required: true,
    includeIfNull: false,
  )


  final String humanControl;



  @JsonKey(
    
    name: r'outcome',
    required: true,
    includeIfNull: false,
  )


  final String outcome;



  @JsonKey(
    
    name: r'tools_used',
    required: true,
    includeIfNull: false,
  )


  final List<String> toolsUsed;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ShowcaseWebsiteCopy &&
      other.source_ == source_ &&
      other.timeTag == timeTag &&
      other.headline == headline &&
      other.ask == ask &&
      other.whatHugoDoes == whatHugoDoes &&
      other.humanControl == humanControl &&
      other.outcome == outcome &&
      other.toolsUsed == toolsUsed;

    @override
    int get hashCode =>
        source_.hashCode +
        timeTag.hashCode +
        headline.hashCode +
        ask.hashCode +
        whatHugoDoes.hashCode +
        humanControl.hashCode +
        outcome.hashCode +
        toolsUsed.hashCode;

  factory ShowcaseWebsiteCopy.fromJson(Map<String, dynamic> json) => _$ShowcaseWebsiteCopyFromJson(json);

  Map<String, dynamic> toJson() => _$ShowcaseWebsiteCopyToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


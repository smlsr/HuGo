//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'showcase_skill_ref.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ShowcaseSkillRef {
  /// Returns a new [ShowcaseSkillRef] instance.
  ShowcaseSkillRef({

    required  this.ref,

    required  this.source_,

    required  this.bot,

    required  this.note,
  });

  @JsonKey(
    
    name: r'ref',
    required: true,
    includeIfNull: false,
  )


  final String ref;



  @JsonKey(
    
    name: r'source',
    required: true,
    includeIfNull: false,
  )


  final ShowcaseSkillRefSource_Enum source_;



  @JsonKey(
    
    name: r'bot',
    required: true,
    includeIfNull: false,
  )


  final String bot;



  @JsonKey(
    
    name: r'note',
    required: true,
    includeIfNull: false,
  )


  final String note;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ShowcaseSkillRef &&
      other.ref == ref &&
      other.source_ == source_ &&
      other.bot == bot &&
      other.note == note;

    @override
    int get hashCode =>
        ref.hashCode +
        source_.hashCode +
        bot.hashCode +
        note.hashCode;

  factory ShowcaseSkillRef.fromJson(Map<String, dynamic> json) => _$ShowcaseSkillRefFromJson(json);

  Map<String, dynamic> toJson() => _$ShowcaseSkillRefToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum ShowcaseSkillRefSource_Enum {
@JsonValue(r'teach')
teach(r'teach'),
@JsonValue(r'plugin')
plugin(r'plugin'),
@JsonValue(r'example')
example(r'example');

const ShowcaseSkillRefSource_Enum(this.value);

final String value;

@override
String toString() => value;
}



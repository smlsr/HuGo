//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'teach_draft.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class TeachDraft {
  /// Returns a new [TeachDraft] instance.
  TeachDraft({

     this.name,

     this.description,

     this.skillMd,

     this.replayYaml,

     this.stepsCount,

     this.compiledAt,
  });

      /// Suggested or saved skill name (lowercase slug or printable label without path separators).
  @JsonKey(
    
    name: r'name',
    required: false,
    includeIfNull: false,
  )


  final String? name;



      /// Human-readable summary of what the taught skill accomplishes.
  @JsonKey(
    
    name: r'description',
    required: false,
    includeIfNull: false,
  )


  final String? description;



      /// Generated seven-section `SKILL.md` instructions (never contains secrets).
  @JsonKey(
    
    name: r'skill_md',
    required: false,
    includeIfNull: false,
  )


  final String? skillMd;



      /// Deterministic fast-replay step plan (`replay.yaml`) with Target descriptors.
  @JsonKey(
    
    name: r'replay_yaml',
    required: false,
    includeIfNull: false,
  )


  final String? replayYaml;



      /// Number of recorded interaction steps compiled into the draft.
          // minimum: 0
  @JsonKey(
    
    name: r'steps_count',
    required: false,
    includeIfNull: false,
  )


  final int? stepsCount;



      /// UTC timestamp when the draft was compiled.
  @JsonKey(
    
    name: r'compiled_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? compiledAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is TeachDraft &&
      other.name == name &&
      other.description == description &&
      other.skillMd == skillMd &&
      other.replayYaml == replayYaml &&
      other.stepsCount == stepsCount &&
      other.compiledAt == compiledAt;

    @override
    int get hashCode =>
        name.hashCode +
        description.hashCode +
        skillMd.hashCode +
        replayYaml.hashCode +
        stepsCount.hashCode +
        compiledAt.hashCode;

  factory TeachDraft.fromJson(Map<String, dynamic> json) => _$TeachDraftFromJson(json);

  Map<String, dynamic> toJson() => _$TeachDraftToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'model_selection.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ModelSelection {
  /// Returns a new [ModelSelection] instance.
  ModelSelection({

    required  this.mode,

     this.profileId,

     this.profileText,

     this.modelRef,

     this.reasoningEffort,
  });

      /// Routing mode (`cloud`, `profile`, or `manual`).
  @JsonKey(
    
    name: r'mode',
    required: true,
    includeIfNull: false,
  )


  final ModelSelectionModeEnum mode;



      /// Stored natural-language model profile ULID (valid only when `mode=profile`, mutually exclusive with `profile_text`).
  @JsonKey(
    
    name: r'profile_id',
    required: false,
    includeIfNull: false,
  )


  final String? profileId;



      /// Inline natural-language routing instructions (valid only when `mode=profile`, mutually exclusive with `profile_id`).
  @JsonKey(
    
    name: r'profile_text',
    required: false,
    includeIfNull: false,
  )


  final String? profileText;



      /// Canonical namespaced model reference (`cloud:<provider>/<model>` or `local:<engine>/<model>`, required when `mode=manual`).
  @JsonKey(
    
    name: r'model_ref',
    required: false,
    includeIfNull: false,
  )


  final String? modelRef;



      /// Adaptive or explicit reasoning effort depth ceiling.
  @JsonKey(
    
    name: r'reasoning_effort',
    required: false,
    includeIfNull: false,
  )


  final ModelSelectionReasoningEffortEnum? reasoningEffort;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ModelSelection &&
      other.mode == mode &&
      other.profileId == profileId &&
      other.profileText == profileText &&
      other.modelRef == modelRef &&
      other.reasoningEffort == reasoningEffort;

    @override
    int get hashCode =>
        mode.hashCode +
        profileId.hashCode +
        profileText.hashCode +
        modelRef.hashCode +
        reasoningEffort.hashCode;

  factory ModelSelection.fromJson(Map<String, dynamic> json) => _$ModelSelectionFromJson(json);

  Map<String, dynamic> toJson() => _$ModelSelectionToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

/// Routing mode (`cloud`, `profile`, or `manual`).
enum ModelSelectionModeEnum {
@JsonValue(r'cloud')
cloud(r'cloud'),
@JsonValue(r'profile')
profile(r'profile'),
@JsonValue(r'manual')
manual(r'manual');

const ModelSelectionModeEnum(this.value);

final String value;

@override
String toString() => value;
}


/// Adaptive or explicit reasoning effort depth ceiling.
enum ModelSelectionReasoningEffortEnum {
@JsonValue(r'auto')
auto(r'auto'),
@JsonValue(r'none')
none(r'none'),
@JsonValue(r'low')
low(r'low'),
@JsonValue(r'medium')
medium(r'medium'),
@JsonValue(r'high')
high(r'high'),
@JsonValue(r'max')
max(r'max');

const ModelSelectionReasoningEffortEnum(this.value);

final String value;

@override
String toString() => value;
}



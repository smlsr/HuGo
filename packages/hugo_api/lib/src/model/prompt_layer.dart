//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/prompt_scope_kind.dart';
import 'package:hugo_api/src/model/prompt_merge_mode.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'prompt_layer.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PromptLayer {
  /// Returns a new [PromptLayer] instance.
  PromptLayer({

    required  this.level,

    required  this.overrideId,

     this.version,

    required  this.mode,

     this.checksum,
  });

  @JsonKey(
    
    name: r'level',
    required: true,
    includeIfNull: false,
  )


  final PromptScopeKind level;



      /// ULID, `builtin:<slot>` or `bots.instructions`.
  @JsonKey(
    
    name: r'override_id',
    required: true,
    includeIfNull: false,
  )


  final String overrideId;



  @JsonKey(
    
    name: r'version',
    required: false,
    includeIfNull: false,
  )


  final int? version;



  @JsonKey(
    
    name: r'mode',
    required: true,
    includeIfNull: false,
  )


  final PromptMergeMode mode;



  @JsonKey(
    
    name: r'checksum',
    required: false,
    includeIfNull: false,
  )


  final String? checksum;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PromptLayer &&
      other.level == level &&
      other.overrideId == overrideId &&
      other.version == version &&
      other.mode == mode &&
      other.checksum == checksum;

    @override
    int get hashCode =>
        level.hashCode +
        overrideId.hashCode +
        version.hashCode +
        mode.hashCode +
        checksum.hashCode;

  factory PromptLayer.fromJson(Map<String, dynamic> json) => _$PromptLayerFromJson(json);

  Map<String, dynamic> toJson() => _$PromptLayerToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


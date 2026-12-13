//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/prompt_merge_mode.dart';
import 'package:hugo_api/src/model/prompt_override_status.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'prompt_override_revision.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PromptOverrideRevision {
  /// Returns a new [PromptOverrideRevision] instance.
  PromptOverrideRevision({

    required  this.id,

    required  this.overrideId,

    required  this.version,

     this.mode,

     this.status,

     this.template,

     this.checksum,

     this.actor,

     this.createdAt,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'override_id',
    required: true,
    includeIfNull: false,
  )


  final String overrideId;



  @JsonKey(
    
    name: r'version',
    required: true,
    includeIfNull: false,
  )


  final int version;



  @JsonKey(
    
    name: r'mode',
    required: false,
    includeIfNull: false,
  )


  final PromptMergeMode? mode;



  @JsonKey(
    
    name: r'status',
    required: false,
    includeIfNull: false,
  )


  final PromptOverrideStatus? status;



  @JsonKey(
    
    name: r'template',
    required: false,
    includeIfNull: false,
  )


  final String? template;



  @JsonKey(
    
    name: r'checksum',
    required: false,
    includeIfNull: false,
  )


  final String? checksum;



  @JsonKey(
    
    name: r'actor',
    required: false,
    includeIfNull: false,
  )


  final String? actor;



  @JsonKey(
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PromptOverrideRevision &&
      other.id == id &&
      other.overrideId == overrideId &&
      other.version == version &&
      other.mode == mode &&
      other.status == status &&
      other.template == template &&
      other.checksum == checksum &&
      other.actor == actor &&
      other.createdAt == createdAt;

    @override
    int get hashCode =>
        id.hashCode +
        overrideId.hashCode +
        version.hashCode +
        mode.hashCode +
        status.hashCode +
        template.hashCode +
        checksum.hashCode +
        actor.hashCode +
        createdAt.hashCode;

  factory PromptOverrideRevision.fromJson(Map<String, dynamic> json) => _$PromptOverrideRevisionFromJson(json);

  Map<String, dynamic> toJson() => _$PromptOverrideRevisionToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


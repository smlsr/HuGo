//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'bot_skill_attachment.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class BotSkillAttachment {
  /// Returns a new [BotSkillAttachment] instance.
  BotSkillAttachment({

     this.botId,

     this.skillId,

     this.attached,

     this.grantId,

     this.createdAt,
  });

  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



  @JsonKey(
    
    name: r'skill_id',
    required: false,
    includeIfNull: false,
  )


  final String? skillId;



  @JsonKey(
    
    name: r'attached',
    required: false,
    includeIfNull: false,
  )


  final bool? attached;



  @JsonKey(
    
    name: r'grant_id',
    required: false,
    includeIfNull: false,
  )


  final String? grantId;



  @JsonKey(
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is BotSkillAttachment &&
      other.botId == botId &&
      other.skillId == skillId &&
      other.attached == attached &&
      other.grantId == grantId &&
      other.createdAt == createdAt;

    @override
    int get hashCode =>
        botId.hashCode +
        skillId.hashCode +
        attached.hashCode +
        grantId.hashCode +
        createdAt.hashCode;

  factory BotSkillAttachment.fromJson(Map<String, dynamic> json) => _$BotSkillAttachmentFromJson(json);

  Map<String, dynamic> toJson() => _$BotSkillAttachmentToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


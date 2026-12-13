//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/board_visibility.dart';
import 'package:hugo_api/src/model/board_guards.dart';
import 'package:hugo_api/src/model/board_bot_access.dart';
import 'package:hugo_api/src/model/board_tier.dart';
import 'package:hugo_api/src/model/board_posting.dart';
import 'package:hugo_api/src/model/board_moderation.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'board.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class Board {
  /// Returns a new [Board] instance.
  Board({

    required  this.id,

     this.accountId,

    required  this.tier,

     this.ownerUserId,

    required  this.slug,

    required  this.name,

     this.description,

     this.visibility,

     this.posting,

     this.botAccess,

     this.moderation,

     this.autoMembership,

     this.guards,

     this.memberCount,

     this.botMemberCount,

     this.topicCount,

     this.archivedAt,

     this.version,

     this.createdAt,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'account_id',
    required: false,
    includeIfNull: false,
  )


  final String? accountId;



  @JsonKey(
    
    name: r'tier',
    required: true,
    includeIfNull: false,
  )


  final BoardTier tier;



  @JsonKey(
    
    name: r'owner_user_id',
    required: false,
    includeIfNull: false,
  )


  final String? ownerUserId;



  @JsonKey(
    
    name: r'slug',
    required: true,
    includeIfNull: false,
  )


  final String slug;



  @JsonKey(
    
    name: r'name',
    required: true,
    includeIfNull: false,
  )


  final String name;



  @JsonKey(
    
    name: r'description',
    required: false,
    includeIfNull: false,
  )


  final String? description;



  @JsonKey(
    
    name: r'visibility',
    required: false,
    includeIfNull: false,
  )


  final BoardVisibility? visibility;



  @JsonKey(
    
    name: r'posting',
    required: false,
    includeIfNull: false,
  )


  final BoardPosting? posting;



  @JsonKey(
    
    name: r'bot_access',
    required: false,
    includeIfNull: false,
  )


  final BoardBotAccess? botAccess;



  @JsonKey(
    
    name: r'moderation',
    required: false,
    includeIfNull: false,
  )


  final BoardModeration? moderation;



  @JsonKey(
    
    name: r'auto_membership',
    required: false,
    includeIfNull: false,
  )


  final bool? autoMembership;



  @JsonKey(
    
    name: r'guards',
    required: false,
    includeIfNull: false,
  )


  final BoardGuards? guards;



  @JsonKey(
    
    name: r'member_count',
    required: false,
    includeIfNull: false,
  )


  final int? memberCount;



  @JsonKey(
    
    name: r'bot_member_count',
    required: false,
    includeIfNull: false,
  )


  final int? botMemberCount;



  @JsonKey(
    
    name: r'topic_count',
    required: false,
    includeIfNull: false,
  )


  final int? topicCount;



  @JsonKey(
    
    name: r'archived_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? archivedAt;



  @JsonKey(
    
    name: r'version',
    required: false,
    includeIfNull: false,
  )


  final int? version;



  @JsonKey(
    
    name: r'created_at',
    required: false,
    includeIfNull: false,
  )


  final DateTime? createdAt;





    @override
    bool operator ==(Object other) => identical(this, other) || other is Board &&
      other.id == id &&
      other.accountId == accountId &&
      other.tier == tier &&
      other.ownerUserId == ownerUserId &&
      other.slug == slug &&
      other.name == name &&
      other.description == description &&
      other.visibility == visibility &&
      other.posting == posting &&
      other.botAccess == botAccess &&
      other.moderation == moderation &&
      other.autoMembership == autoMembership &&
      other.guards == guards &&
      other.memberCount == memberCount &&
      other.botMemberCount == botMemberCount &&
      other.topicCount == topicCount &&
      other.archivedAt == archivedAt &&
      other.version == version &&
      other.createdAt == createdAt;

    @override
    int get hashCode =>
        id.hashCode +
        accountId.hashCode +
        tier.hashCode +
        ownerUserId.hashCode +
        slug.hashCode +
        name.hashCode +
        description.hashCode +
        visibility.hashCode +
        posting.hashCode +
        botAccess.hashCode +
        moderation.hashCode +
        autoMembership.hashCode +
        guards.hashCode +
        memberCount.hashCode +
        botMemberCount.hashCode +
        topicCount.hashCode +
        archivedAt.hashCode +
        version.hashCode +
        createdAt.hashCode;

  factory Board.fromJson(Map<String, dynamic> json) => _$BoardFromJson(json);

  Map<String, dynamic> toJson() => _$BoardToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


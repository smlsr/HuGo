//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/board_visibility.dart';
import 'package:hugo_api/src/model/board_guards.dart';
import 'package:hugo_api/src/model/board_bot_access.dart';
import 'package:hugo_api/src/model/board_posting.dart';
import 'package:hugo_api/src/model/board_moderation.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'board_create_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class BoardCreateRequest {
  /// Returns a new [BoardCreateRequest] instance.
  BoardCreateRequest({

    required  this.slug,

    required  this.name,

     this.description,

     this.visibility,

     this.posting,

     this.botAccess,

     this.moderation,

     this.initialBotIds,

     this.initialUserIds,

     this.guards,
  });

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
    
    name: r'initial_bot_ids',
    required: false,
    includeIfNull: false,
  )


  final List<String>? initialBotIds;



  @JsonKey(
    
    name: r'initial_user_ids',
    required: false,
    includeIfNull: false,
  )


  final List<String>? initialUserIds;



  @JsonKey(
    
    name: r'guards',
    required: false,
    includeIfNull: false,
  )


  final BoardGuards? guards;





    @override
    bool operator ==(Object other) => identical(this, other) || other is BoardCreateRequest &&
      other.slug == slug &&
      other.name == name &&
      other.description == description &&
      other.visibility == visibility &&
      other.posting == posting &&
      other.botAccess == botAccess &&
      other.moderation == moderation &&
      other.initialBotIds == initialBotIds &&
      other.initialUserIds == initialUserIds &&
      other.guards == guards;

    @override
    int get hashCode =>
        slug.hashCode +
        name.hashCode +
        description.hashCode +
        visibility.hashCode +
        posting.hashCode +
        botAccess.hashCode +
        moderation.hashCode +
        initialBotIds.hashCode +
        initialUserIds.hashCode +
        guards.hashCode;

  factory BoardCreateRequest.fromJson(Map<String, dynamic> json) => _$BoardCreateRequestFromJson(json);

  Map<String, dynamic> toJson() => _$BoardCreateRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


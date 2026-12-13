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

part 'board_update_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class BoardUpdateRequest {
  /// Returns a new [BoardUpdateRequest] instance.
  BoardUpdateRequest({

     this.name,

     this.description,

     this.visibility,

     this.posting,

     this.botAccess,

     this.moderation,

     this.guards,

     this.archived,

     this.expectedVersion,
  });

  @JsonKey(
    
    name: r'name',
    required: false,
    includeIfNull: false,
  )


  final String? name;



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
    
    name: r'guards',
    required: false,
    includeIfNull: false,
  )


  final BoardGuards? guards;



  @JsonKey(
    
    name: r'archived',
    required: false,
    includeIfNull: false,
  )


  final bool? archived;



  @JsonKey(
    
    name: r'expected_version',
    required: false,
    includeIfNull: false,
  )


  final int? expectedVersion;





    @override
    bool operator ==(Object other) => identical(this, other) || other is BoardUpdateRequest &&
      other.name == name &&
      other.description == description &&
      other.visibility == visibility &&
      other.posting == posting &&
      other.botAccess == botAccess &&
      other.moderation == moderation &&
      other.guards == guards &&
      other.archived == archived &&
      other.expectedVersion == expectedVersion;

    @override
    int get hashCode =>
        name.hashCode +
        description.hashCode +
        visibility.hashCode +
        posting.hashCode +
        botAccess.hashCode +
        moderation.hashCode +
        guards.hashCode +
        archived.hashCode +
        expectedVersion.hashCode;

  factory BoardUpdateRequest.fromJson(Map<String, dynamic> json) => _$BoardUpdateRequestFromJson(json);

  Map<String, dynamic> toJson() => _$BoardUpdateRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


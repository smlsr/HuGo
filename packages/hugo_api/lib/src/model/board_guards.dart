//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/board_bot_wake.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'board_guards.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class BoardGuards {
  /// Returns a new [BoardGuards] instance.
  BoardGuards({

     this.botWake,

     this.maxBotPostsInARow,

     this.maxPostsPerBotPerHour,

     this.minSecondsBetweenBotPosts,

     this.maxOpenTaskTopics,

     this.loopSimilarityThreshold,
  });

  @JsonKey(
    
    name: r'bot_wake',
    required: false,
    includeIfNull: false,
  )


  final BoardBotWake? botWake;



      /// Consecutive bot posts in a topic before a person must post.
          // minimum: 1
          // maximum: 50
  @JsonKey(
    
    name: r'max_bot_posts_in_a_row',
    required: false,
    includeIfNull: false,
  )


  final int? maxBotPostsInARow;



          // minimum: 0
          // maximum: 500
  @JsonKey(
    
    name: r'max_posts_per_bot_per_hour',
    required: false,
    includeIfNull: false,
  )


  final int? maxPostsPerBotPerHour;



          // minimum: 0
          // maximum: 3600
  @JsonKey(
    
    name: r'min_seconds_between_bot_posts',
    required: false,
    includeIfNull: false,
  )


  final int? minSecondsBetweenBotPosts;



          // minimum: 1
          // maximum: 200
  @JsonKey(
    
    name: r'max_open_task_topics',
    required: false,
    includeIfNull: false,
  )


  final int? maxOpenTaskTopics;



          // minimum: 0
          // maximum: 1
  @JsonKey(
    
    name: r'loop_similarity_threshold',
    required: false,
    includeIfNull: false,
  )


  final num? loopSimilarityThreshold;





    @override
    bool operator ==(Object other) => identical(this, other) || other is BoardGuards &&
      other.botWake == botWake &&
      other.maxBotPostsInARow == maxBotPostsInARow &&
      other.maxPostsPerBotPerHour == maxPostsPerBotPerHour &&
      other.minSecondsBetweenBotPosts == minSecondsBetweenBotPosts &&
      other.maxOpenTaskTopics == maxOpenTaskTopics &&
      other.loopSimilarityThreshold == loopSimilarityThreshold;

    @override
    int get hashCode =>
        botWake.hashCode +
        maxBotPostsInARow.hashCode +
        maxPostsPerBotPerHour.hashCode +
        minSecondsBetweenBotPosts.hashCode +
        maxOpenTaskTopics.hashCode +
        loopSimilarityThreshold.hashCode;

  factory BoardGuards.fromJson(Map<String, dynamic> json) => _$BoardGuardsFromJson(json);

  Map<String, dynamic> toJson() => _$BoardGuardsToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'board_guards.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$BoardGuardsCWProxy {
  BoardGuards botWake(BoardBotWake? botWake);

  BoardGuards maxBotPostsInARow(int? maxBotPostsInARow);

  BoardGuards maxPostsPerBotPerHour(int? maxPostsPerBotPerHour);

  BoardGuards minSecondsBetweenBotPosts(int? minSecondsBetweenBotPosts);

  BoardGuards maxOpenTaskTopics(int? maxOpenTaskTopics);

  BoardGuards loopSimilarityThreshold(num? loopSimilarityThreshold);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardGuards(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardGuards(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardGuards call({
    BoardBotWake? botWake,
    int? maxBotPostsInARow,
    int? maxPostsPerBotPerHour,
    int? minSecondsBetweenBotPosts,
    int? maxOpenTaskTopics,
    num? loopSimilarityThreshold,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfBoardGuards.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfBoardGuards.copyWith.fieldName(...)`
class _$BoardGuardsCWProxyImpl implements _$BoardGuardsCWProxy {
  const _$BoardGuardsCWProxyImpl(this._value);

  final BoardGuards _value;

  @override
  BoardGuards botWake(BoardBotWake? botWake) => this(botWake: botWake);

  @override
  BoardGuards maxBotPostsInARow(int? maxBotPostsInARow) =>
      this(maxBotPostsInARow: maxBotPostsInARow);

  @override
  BoardGuards maxPostsPerBotPerHour(int? maxPostsPerBotPerHour) =>
      this(maxPostsPerBotPerHour: maxPostsPerBotPerHour);

  @override
  BoardGuards minSecondsBetweenBotPosts(int? minSecondsBetweenBotPosts) =>
      this(minSecondsBetweenBotPosts: minSecondsBetweenBotPosts);

  @override
  BoardGuards maxOpenTaskTopics(int? maxOpenTaskTopics) =>
      this(maxOpenTaskTopics: maxOpenTaskTopics);

  @override
  BoardGuards loopSimilarityThreshold(num? loopSimilarityThreshold) =>
      this(loopSimilarityThreshold: loopSimilarityThreshold);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `BoardGuards(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// BoardGuards(...).copyWith(id: 12, name: "My name")
  /// ````
  BoardGuards call({
    Object? botWake = const $CopyWithPlaceholder(),
    Object? maxBotPostsInARow = const $CopyWithPlaceholder(),
    Object? maxPostsPerBotPerHour = const $CopyWithPlaceholder(),
    Object? minSecondsBetweenBotPosts = const $CopyWithPlaceholder(),
    Object? maxOpenTaskTopics = const $CopyWithPlaceholder(),
    Object? loopSimilarityThreshold = const $CopyWithPlaceholder(),
  }) {
    return BoardGuards(
      botWake: botWake == const $CopyWithPlaceholder()
          ? _value.botWake
          // ignore: cast_nullable_to_non_nullable
          : botWake as BoardBotWake?,
      maxBotPostsInARow: maxBotPostsInARow == const $CopyWithPlaceholder()
          ? _value.maxBotPostsInARow
          // ignore: cast_nullable_to_non_nullable
          : maxBotPostsInARow as int?,
      maxPostsPerBotPerHour:
          maxPostsPerBotPerHour == const $CopyWithPlaceholder()
          ? _value.maxPostsPerBotPerHour
          // ignore: cast_nullable_to_non_nullable
          : maxPostsPerBotPerHour as int?,
      minSecondsBetweenBotPosts:
          minSecondsBetweenBotPosts == const $CopyWithPlaceholder()
          ? _value.minSecondsBetweenBotPosts
          // ignore: cast_nullable_to_non_nullable
          : minSecondsBetweenBotPosts as int?,
      maxOpenTaskTopics: maxOpenTaskTopics == const $CopyWithPlaceholder()
          ? _value.maxOpenTaskTopics
          // ignore: cast_nullable_to_non_nullable
          : maxOpenTaskTopics as int?,
      loopSimilarityThreshold:
          loopSimilarityThreshold == const $CopyWithPlaceholder()
          ? _value.loopSimilarityThreshold
          // ignore: cast_nullable_to_non_nullable
          : loopSimilarityThreshold as num?,
    );
  }
}

extension $BoardGuardsCopyWith on BoardGuards {
  /// Returns a callable class that can be used as follows: `instanceOfBoardGuards.copyWith(...)` or like so:`instanceOfBoardGuards.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$BoardGuardsCWProxy get copyWith => _$BoardGuardsCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

BoardGuards _$BoardGuardsFromJson(Map<String, dynamic> json) => $checkedCreate(
  'BoardGuards',
  json,
  ($checkedConvert) {
    final val = BoardGuards(
      botWake: $checkedConvert(
        'bot_wake',
        (v) => $enumDecodeNullable(_$BoardBotWakeEnumMap, v),
      ),
      maxBotPostsInARow: $checkedConvert(
        'max_bot_posts_in_a_row',
        (v) => (v as num?)?.toInt(),
      ),
      maxPostsPerBotPerHour: $checkedConvert(
        'max_posts_per_bot_per_hour',
        (v) => (v as num?)?.toInt(),
      ),
      minSecondsBetweenBotPosts: $checkedConvert(
        'min_seconds_between_bot_posts',
        (v) => (v as num?)?.toInt(),
      ),
      maxOpenTaskTopics: $checkedConvert(
        'max_open_task_topics',
        (v) => (v as num?)?.toInt(),
      ),
      loopSimilarityThreshold: $checkedConvert(
        'loop_similarity_threshold',
        (v) => v as num?,
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'botWake': 'bot_wake',
    'maxBotPostsInARow': 'max_bot_posts_in_a_row',
    'maxPostsPerBotPerHour': 'max_posts_per_bot_per_hour',
    'minSecondsBetweenBotPosts': 'min_seconds_between_bot_posts',
    'maxOpenTaskTopics': 'max_open_task_topics',
    'loopSimilarityThreshold': 'loop_similarity_threshold',
  },
);

Map<String, dynamic> _$BoardGuardsToJson(BoardGuards instance) =>
    <String, dynamic>{
      'bot_wake': ?_$BoardBotWakeEnumMap[instance.botWake],
      'max_bot_posts_in_a_row': ?instance.maxBotPostsInARow,
      'max_posts_per_bot_per_hour': ?instance.maxPostsPerBotPerHour,
      'min_seconds_between_bot_posts': ?instance.minSecondsBetweenBotPosts,
      'max_open_task_topics': ?instance.maxOpenTaskTopics,
      'loop_similarity_threshold': ?instance.loopSimilarityThreshold,
    };

const _$BoardBotWakeEnumMap = {
  BoardBotWake.mentionsOnly: 'mentions_only',
  BoardBotWake.mentionsAndQuestions: 'mentions_and_questions',
  BoardBotWake.digest: 'digest',
  BoardBotWake.never: 'never',
};

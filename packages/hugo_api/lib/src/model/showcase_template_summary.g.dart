// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'showcase_template_summary.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ShowcaseTemplateSummaryCWProxy {
  ShowcaseTemplateSummary id(String id);

  ShowcaseTemplateSummary realm(ShowcaseRealm realm);

  ShowcaseTemplateSummary rank(int rank);

  ShowcaseTemplateSummary headline(String headline);

  ShowcaseTemplateSummary timeTag(String timeTag);

  ShowcaseTemplateSummary summary(String summary);

  ShowcaseTemplateSummary creationModes(List<String> creationModes);

  ShowcaseTemplateSummary integrations(List<String> integrations);

  ShowcaseTemplateSummary botCount(int botCount);

  ShowcaseTemplateSummary routineCount(int routineCount);

  ShowcaseTemplateSummary gaps(List<String> gaps);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcaseTemplateSummary(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcaseTemplateSummary(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcaseTemplateSummary call({
    String id,
    ShowcaseRealm realm,
    int rank,
    String headline,
    String timeTag,
    String summary,
    List<String> creationModes,
    List<String> integrations,
    int botCount,
    int routineCount,
    List<String> gaps,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfShowcaseTemplateSummary.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfShowcaseTemplateSummary.copyWith.fieldName(...)`
class _$ShowcaseTemplateSummaryCWProxyImpl
    implements _$ShowcaseTemplateSummaryCWProxy {
  const _$ShowcaseTemplateSummaryCWProxyImpl(this._value);

  final ShowcaseTemplateSummary _value;

  @override
  ShowcaseTemplateSummary id(String id) => this(id: id);

  @override
  ShowcaseTemplateSummary realm(ShowcaseRealm realm) => this(realm: realm);

  @override
  ShowcaseTemplateSummary rank(int rank) => this(rank: rank);

  @override
  ShowcaseTemplateSummary headline(String headline) => this(headline: headline);

  @override
  ShowcaseTemplateSummary timeTag(String timeTag) => this(timeTag: timeTag);

  @override
  ShowcaseTemplateSummary summary(String summary) => this(summary: summary);

  @override
  ShowcaseTemplateSummary creationModes(List<String> creationModes) =>
      this(creationModes: creationModes);

  @override
  ShowcaseTemplateSummary integrations(List<String> integrations) =>
      this(integrations: integrations);

  @override
  ShowcaseTemplateSummary botCount(int botCount) => this(botCount: botCount);

  @override
  ShowcaseTemplateSummary routineCount(int routineCount) =>
      this(routineCount: routineCount);

  @override
  ShowcaseTemplateSummary gaps(List<String> gaps) => this(gaps: gaps);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcaseTemplateSummary(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcaseTemplateSummary(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcaseTemplateSummary call({
    Object? id = const $CopyWithPlaceholder(),
    Object? realm = const $CopyWithPlaceholder(),
    Object? rank = const $CopyWithPlaceholder(),
    Object? headline = const $CopyWithPlaceholder(),
    Object? timeTag = const $CopyWithPlaceholder(),
    Object? summary = const $CopyWithPlaceholder(),
    Object? creationModes = const $CopyWithPlaceholder(),
    Object? integrations = const $CopyWithPlaceholder(),
    Object? botCount = const $CopyWithPlaceholder(),
    Object? routineCount = const $CopyWithPlaceholder(),
    Object? gaps = const $CopyWithPlaceholder(),
  }) {
    return ShowcaseTemplateSummary(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      realm: realm == const $CopyWithPlaceholder()
          ? _value.realm
          // ignore: cast_nullable_to_non_nullable
          : realm as ShowcaseRealm,
      rank: rank == const $CopyWithPlaceholder()
          ? _value.rank
          // ignore: cast_nullable_to_non_nullable
          : rank as int,
      headline: headline == const $CopyWithPlaceholder()
          ? _value.headline
          // ignore: cast_nullable_to_non_nullable
          : headline as String,
      timeTag: timeTag == const $CopyWithPlaceholder()
          ? _value.timeTag
          // ignore: cast_nullable_to_non_nullable
          : timeTag as String,
      summary: summary == const $CopyWithPlaceholder()
          ? _value.summary
          // ignore: cast_nullable_to_non_nullable
          : summary as String,
      creationModes: creationModes == const $CopyWithPlaceholder()
          ? _value.creationModes
          // ignore: cast_nullable_to_non_nullable
          : creationModes as List<String>,
      integrations: integrations == const $CopyWithPlaceholder()
          ? _value.integrations
          // ignore: cast_nullable_to_non_nullable
          : integrations as List<String>,
      botCount: botCount == const $CopyWithPlaceholder()
          ? _value.botCount
          // ignore: cast_nullable_to_non_nullable
          : botCount as int,
      routineCount: routineCount == const $CopyWithPlaceholder()
          ? _value.routineCount
          // ignore: cast_nullable_to_non_nullable
          : routineCount as int,
      gaps: gaps == const $CopyWithPlaceholder()
          ? _value.gaps
          // ignore: cast_nullable_to_non_nullable
          : gaps as List<String>,
    );
  }
}

extension $ShowcaseTemplateSummaryCopyWith on ShowcaseTemplateSummary {
  /// Returns a callable class that can be used as follows: `instanceOfShowcaseTemplateSummary.copyWith(...)` or like so:`instanceOfShowcaseTemplateSummary.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ShowcaseTemplateSummaryCWProxy get copyWith =>
      _$ShowcaseTemplateSummaryCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ShowcaseTemplateSummary _$ShowcaseTemplateSummaryFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'ShowcaseTemplateSummary',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'id',
        'realm',
        'rank',
        'headline',
        'time_tag',
        'summary',
        'creation_modes',
        'integrations',
        'bot_count',
        'routine_count',
        'gaps',
      ],
    );
    final val = ShowcaseTemplateSummary(
      id: $checkedConvert('id', (v) => v as String),
      realm: $checkedConvert(
        'realm',
        (v) => $enumDecode(_$ShowcaseRealmEnumMap, v),
      ),
      rank: $checkedConvert('rank', (v) => (v as num).toInt()),
      headline: $checkedConvert('headline', (v) => v as String),
      timeTag: $checkedConvert('time_tag', (v) => v as String),
      summary: $checkedConvert('summary', (v) => v as String),
      creationModes: $checkedConvert(
        'creation_modes',
        (v) => (v as List<dynamic>).map((e) => e as String).toList(),
      ),
      integrations: $checkedConvert(
        'integrations',
        (v) => (v as List<dynamic>).map((e) => e as String).toList(),
      ),
      botCount: $checkedConvert('bot_count', (v) => (v as num).toInt()),
      routineCount: $checkedConvert('routine_count', (v) => (v as num).toInt()),
      gaps: $checkedConvert(
        'gaps',
        (v) => (v as List<dynamic>).map((e) => e as String).toList(),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'timeTag': 'time_tag',
    'creationModes': 'creation_modes',
    'botCount': 'bot_count',
    'routineCount': 'routine_count',
  },
);

Map<String, dynamic> _$ShowcaseTemplateSummaryToJson(
  ShowcaseTemplateSummary instance,
) => <String, dynamic>{
  'id': instance.id,
  'realm': _$ShowcaseRealmEnumMap[instance.realm]!,
  'rank': instance.rank,
  'headline': instance.headline,
  'time_tag': instance.timeTag,
  'summary': instance.summary,
  'creation_modes': instance.creationModes,
  'integrations': instance.integrations,
  'bot_count': instance.botCount,
  'routine_count': instance.routineCount,
  'gaps': instance.gaps,
};

const _$ShowcaseRealmEnumMap = {
  ShowcaseRealm.atHome: 'at_home',
  ShowcaseRealm.atWork: 'at_work',
  ShowcaseRealm.forBuilders: 'for_builders',
  ShowcaseRealm.forFounders: 'for_founders',
};

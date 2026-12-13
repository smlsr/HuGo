// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'showcase_website_copy.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ShowcaseWebsiteCopyCWProxy {
  ShowcaseWebsiteCopy source_(String source_);

  ShowcaseWebsiteCopy timeTag(String timeTag);

  ShowcaseWebsiteCopy headline(String headline);

  ShowcaseWebsiteCopy ask(String ask);

  ShowcaseWebsiteCopy whatHugoDoes(List<String> whatHugoDoes);

  ShowcaseWebsiteCopy humanControl(String humanControl);

  ShowcaseWebsiteCopy outcome(String outcome);

  ShowcaseWebsiteCopy toolsUsed(List<String> toolsUsed);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcaseWebsiteCopy(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcaseWebsiteCopy(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcaseWebsiteCopy call({
    String source_,
    String timeTag,
    String headline,
    String ask,
    List<String> whatHugoDoes,
    String humanControl,
    String outcome,
    List<String> toolsUsed,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfShowcaseWebsiteCopy.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfShowcaseWebsiteCopy.copyWith.fieldName(...)`
class _$ShowcaseWebsiteCopyCWProxyImpl implements _$ShowcaseWebsiteCopyCWProxy {
  const _$ShowcaseWebsiteCopyCWProxyImpl(this._value);

  final ShowcaseWebsiteCopy _value;

  @override
  ShowcaseWebsiteCopy source_(String source_) => this(source_: source_);

  @override
  ShowcaseWebsiteCopy timeTag(String timeTag) => this(timeTag: timeTag);

  @override
  ShowcaseWebsiteCopy headline(String headline) => this(headline: headline);

  @override
  ShowcaseWebsiteCopy ask(String ask) => this(ask: ask);

  @override
  ShowcaseWebsiteCopy whatHugoDoes(List<String> whatHugoDoes) =>
      this(whatHugoDoes: whatHugoDoes);

  @override
  ShowcaseWebsiteCopy humanControl(String humanControl) =>
      this(humanControl: humanControl);

  @override
  ShowcaseWebsiteCopy outcome(String outcome) => this(outcome: outcome);

  @override
  ShowcaseWebsiteCopy toolsUsed(List<String> toolsUsed) =>
      this(toolsUsed: toolsUsed);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcaseWebsiteCopy(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcaseWebsiteCopy(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcaseWebsiteCopy call({
    Object? source_ = const $CopyWithPlaceholder(),
    Object? timeTag = const $CopyWithPlaceholder(),
    Object? headline = const $CopyWithPlaceholder(),
    Object? ask = const $CopyWithPlaceholder(),
    Object? whatHugoDoes = const $CopyWithPlaceholder(),
    Object? humanControl = const $CopyWithPlaceholder(),
    Object? outcome = const $CopyWithPlaceholder(),
    Object? toolsUsed = const $CopyWithPlaceholder(),
  }) {
    return ShowcaseWebsiteCopy(
      source_: source_ == const $CopyWithPlaceholder()
          ? _value.source_
          // ignore: cast_nullable_to_non_nullable
          : source_ as String,
      timeTag: timeTag == const $CopyWithPlaceholder()
          ? _value.timeTag
          // ignore: cast_nullable_to_non_nullable
          : timeTag as String,
      headline: headline == const $CopyWithPlaceholder()
          ? _value.headline
          // ignore: cast_nullable_to_non_nullable
          : headline as String,
      ask: ask == const $CopyWithPlaceholder()
          ? _value.ask
          // ignore: cast_nullable_to_non_nullable
          : ask as String,
      whatHugoDoes: whatHugoDoes == const $CopyWithPlaceholder()
          ? _value.whatHugoDoes
          // ignore: cast_nullable_to_non_nullable
          : whatHugoDoes as List<String>,
      humanControl: humanControl == const $CopyWithPlaceholder()
          ? _value.humanControl
          // ignore: cast_nullable_to_non_nullable
          : humanControl as String,
      outcome: outcome == const $CopyWithPlaceholder()
          ? _value.outcome
          // ignore: cast_nullable_to_non_nullable
          : outcome as String,
      toolsUsed: toolsUsed == const $CopyWithPlaceholder()
          ? _value.toolsUsed
          // ignore: cast_nullable_to_non_nullable
          : toolsUsed as List<String>,
    );
  }
}

extension $ShowcaseWebsiteCopyCopyWith on ShowcaseWebsiteCopy {
  /// Returns a callable class that can be used as follows: `instanceOfShowcaseWebsiteCopy.copyWith(...)` or like so:`instanceOfShowcaseWebsiteCopy.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ShowcaseWebsiteCopyCWProxy get copyWith =>
      _$ShowcaseWebsiteCopyCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ShowcaseWebsiteCopy _$ShowcaseWebsiteCopyFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'ShowcaseWebsiteCopy',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const [
            'source',
            'time_tag',
            'headline',
            'ask',
            'what_hugo_does',
            'human_control',
            'outcome',
            'tools_used',
          ],
        );
        final val = ShowcaseWebsiteCopy(
          source_: $checkedConvert('source', (v) => v as String),
          timeTag: $checkedConvert('time_tag', (v) => v as String),
          headline: $checkedConvert('headline', (v) => v as String),
          ask: $checkedConvert('ask', (v) => v as String),
          whatHugoDoes: $checkedConvert(
            'what_hugo_does',
            (v) => (v as List<dynamic>).map((e) => e as String).toList(),
          ),
          humanControl: $checkedConvert('human_control', (v) => v as String),
          outcome: $checkedConvert('outcome', (v) => v as String),
          toolsUsed: $checkedConvert(
            'tools_used',
            (v) => (v as List<dynamic>).map((e) => e as String).toList(),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'source_': 'source',
        'timeTag': 'time_tag',
        'whatHugoDoes': 'what_hugo_does',
        'humanControl': 'human_control',
        'toolsUsed': 'tools_used',
      },
    );

Map<String, dynamic> _$ShowcaseWebsiteCopyToJson(
  ShowcaseWebsiteCopy instance,
) => <String, dynamic>{
  'source': instance.source_,
  'time_tag': instance.timeTag,
  'headline': instance.headline,
  'ask': instance.ask,
  'what_hugo_does': instance.whatHugoDoes,
  'human_control': instance.humanControl,
  'outcome': instance.outcome,
  'tools_used': instance.toolsUsed,
};

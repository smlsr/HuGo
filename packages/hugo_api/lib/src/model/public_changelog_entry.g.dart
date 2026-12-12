// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'public_changelog_entry.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PublicChangelogEntryCWProxy {
  PublicChangelogEntry version(String version);

  PublicChangelogEntry date(String date);

  PublicChangelogEntry channel(PublicClientChannel channel);

  PublicChangelogEntry title(String title);

  PublicChangelogEntry highlights(List<String> highlights);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PublicChangelogEntry(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PublicChangelogEntry(...).copyWith(id: 12, name: "My name")
  /// ````
  PublicChangelogEntry call({
    String version,
    String date,
    PublicClientChannel channel,
    String title,
    List<String> highlights,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPublicChangelogEntry.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPublicChangelogEntry.copyWith.fieldName(...)`
class _$PublicChangelogEntryCWProxyImpl
    implements _$PublicChangelogEntryCWProxy {
  const _$PublicChangelogEntryCWProxyImpl(this._value);

  final PublicChangelogEntry _value;

  @override
  PublicChangelogEntry version(String version) => this(version: version);

  @override
  PublicChangelogEntry date(String date) => this(date: date);

  @override
  PublicChangelogEntry channel(PublicClientChannel channel) =>
      this(channel: channel);

  @override
  PublicChangelogEntry title(String title) => this(title: title);

  @override
  PublicChangelogEntry highlights(List<String> highlights) =>
      this(highlights: highlights);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PublicChangelogEntry(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PublicChangelogEntry(...).copyWith(id: 12, name: "My name")
  /// ````
  PublicChangelogEntry call({
    Object? version = const $CopyWithPlaceholder(),
    Object? date = const $CopyWithPlaceholder(),
    Object? channel = const $CopyWithPlaceholder(),
    Object? title = const $CopyWithPlaceholder(),
    Object? highlights = const $CopyWithPlaceholder(),
  }) {
    return PublicChangelogEntry(
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as String,
      date: date == const $CopyWithPlaceholder()
          ? _value.date
          // ignore: cast_nullable_to_non_nullable
          : date as String,
      channel: channel == const $CopyWithPlaceholder()
          ? _value.channel
          // ignore: cast_nullable_to_non_nullable
          : channel as PublicClientChannel,
      title: title == const $CopyWithPlaceholder()
          ? _value.title
          // ignore: cast_nullable_to_non_nullable
          : title as String,
      highlights: highlights == const $CopyWithPlaceholder()
          ? _value.highlights
          // ignore: cast_nullable_to_non_nullable
          : highlights as List<String>,
    );
  }
}

extension $PublicChangelogEntryCopyWith on PublicChangelogEntry {
  /// Returns a callable class that can be used as follows: `instanceOfPublicChangelogEntry.copyWith(...)` or like so:`instanceOfPublicChangelogEntry.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PublicChangelogEntryCWProxy get copyWith =>
      _$PublicChangelogEntryCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PublicChangelogEntry _$PublicChangelogEntryFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('PublicChangelogEntry', json, ($checkedConvert) {
  $checkKeys(
    json,
    requiredKeys: const ['version', 'date', 'channel', 'title', 'highlights'],
  );
  final val = PublicChangelogEntry(
    version: $checkedConvert('version', (v) => v as String),
    date: $checkedConvert('date', (v) => v as String),
    channel: $checkedConvert(
      'channel',
      (v) => $enumDecode(_$PublicClientChannelEnumMap, v),
    ),
    title: $checkedConvert('title', (v) => v as String),
    highlights: $checkedConvert(
      'highlights',
      (v) => (v as List<dynamic>).map((e) => e as String).toList(),
    ),
  );
  return val;
});

Map<String, dynamic> _$PublicChangelogEntryToJson(
  PublicChangelogEntry instance,
) => <String, dynamic>{
  'version': instance.version,
  'date': instance.date,
  'channel': _$PublicClientChannelEnumMap[instance.channel]!,
  'title': instance.title,
  'highlights': instance.highlights,
};

const _$PublicClientChannelEnumMap = {
  PublicClientChannel.stable: 'stable',
  PublicClientChannel.testflight: 'testflight',
  PublicClientChannel.beta: 'beta',
  PublicClientChannel.earlyAccess: 'early_access',
};

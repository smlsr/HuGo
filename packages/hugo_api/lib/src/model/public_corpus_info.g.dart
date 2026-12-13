// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'public_corpus_info.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PublicCorpusInfoCWProxy {
  PublicCorpusInfo computerImageVersion(String computerImageVersion);

  PublicCorpusInfo pluginsBundleHash(String pluginsBundleHash);

  PublicCorpusInfo schemaVersion(String schemaVersion);

  PublicCorpusInfo builtAt(String builtAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PublicCorpusInfo(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PublicCorpusInfo(...).copyWith(id: 12, name: "My name")
  /// ````
  PublicCorpusInfo call({
    String computerImageVersion,
    String pluginsBundleHash,
    String schemaVersion,
    String builtAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPublicCorpusInfo.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPublicCorpusInfo.copyWith.fieldName(...)`
class _$PublicCorpusInfoCWProxyImpl implements _$PublicCorpusInfoCWProxy {
  const _$PublicCorpusInfoCWProxyImpl(this._value);

  final PublicCorpusInfo _value;

  @override
  PublicCorpusInfo computerImageVersion(String computerImageVersion) =>
      this(computerImageVersion: computerImageVersion);

  @override
  PublicCorpusInfo pluginsBundleHash(String pluginsBundleHash) =>
      this(pluginsBundleHash: pluginsBundleHash);

  @override
  PublicCorpusInfo schemaVersion(String schemaVersion) =>
      this(schemaVersion: schemaVersion);

  @override
  PublicCorpusInfo builtAt(String builtAt) => this(builtAt: builtAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PublicCorpusInfo(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PublicCorpusInfo(...).copyWith(id: 12, name: "My name")
  /// ````
  PublicCorpusInfo call({
    Object? computerImageVersion = const $CopyWithPlaceholder(),
    Object? pluginsBundleHash = const $CopyWithPlaceholder(),
    Object? schemaVersion = const $CopyWithPlaceholder(),
    Object? builtAt = const $CopyWithPlaceholder(),
  }) {
    return PublicCorpusInfo(
      computerImageVersion: computerImageVersion == const $CopyWithPlaceholder()
          ? _value.computerImageVersion
          // ignore: cast_nullable_to_non_nullable
          : computerImageVersion as String,
      pluginsBundleHash: pluginsBundleHash == const $CopyWithPlaceholder()
          ? _value.pluginsBundleHash
          // ignore: cast_nullable_to_non_nullable
          : pluginsBundleHash as String,
      schemaVersion: schemaVersion == const $CopyWithPlaceholder()
          ? _value.schemaVersion
          // ignore: cast_nullable_to_non_nullable
          : schemaVersion as String,
      builtAt: builtAt == const $CopyWithPlaceholder()
          ? _value.builtAt
          // ignore: cast_nullable_to_non_nullable
          : builtAt as String,
    );
  }
}

extension $PublicCorpusInfoCopyWith on PublicCorpusInfo {
  /// Returns a callable class that can be used as follows: `instanceOfPublicCorpusInfo.copyWith(...)` or like so:`instanceOfPublicCorpusInfo.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PublicCorpusInfoCWProxy get copyWith => _$PublicCorpusInfoCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PublicCorpusInfo _$PublicCorpusInfoFromJson(Map<String, dynamic> json) =>
    $checkedCreate('PublicCorpusInfo', json, ($checkedConvert) {
      $checkKeys(
        json,
        requiredKeys: const [
          'computerImageVersion',
          'pluginsBundleHash',
          'schemaVersion',
          'builtAt',
        ],
      );
      final val = PublicCorpusInfo(
        computerImageVersion: $checkedConvert(
          'computerImageVersion',
          (v) => v as String,
        ),
        pluginsBundleHash: $checkedConvert(
          'pluginsBundleHash',
          (v) => v as String,
        ),
        schemaVersion: $checkedConvert('schemaVersion', (v) => v as String),
        builtAt: $checkedConvert('builtAt', (v) => v as String),
      );
      return val;
    });

Map<String, dynamic> _$PublicCorpusInfoToJson(PublicCorpusInfo instance) =>
    <String, dynamic>{
      'computerImageVersion': instance.computerImageVersion,
      'pluginsBundleHash': instance.pluginsBundleHash,
      'schemaVersion': instance.schemaVersion,
      'builtAt': instance.builtAt,
    };

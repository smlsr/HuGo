// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'prompt_layer.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PromptLayerCWProxy {
  PromptLayer level(PromptScopeKind level);

  PromptLayer overrideId(String overrideId);

  PromptLayer version(int? version);

  PromptLayer mode(PromptMergeMode mode);

  PromptLayer checksum(String? checksum);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromptLayer(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromptLayer(...).copyWith(id: 12, name: "My name")
  /// ````
  PromptLayer call({
    PromptScopeKind level,
    String overrideId,
    int? version,
    PromptMergeMode mode,
    String? checksum,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPromptLayer.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPromptLayer.copyWith.fieldName(...)`
class _$PromptLayerCWProxyImpl implements _$PromptLayerCWProxy {
  const _$PromptLayerCWProxyImpl(this._value);

  final PromptLayer _value;

  @override
  PromptLayer level(PromptScopeKind level) => this(level: level);

  @override
  PromptLayer overrideId(String overrideId) => this(overrideId: overrideId);

  @override
  PromptLayer version(int? version) => this(version: version);

  @override
  PromptLayer mode(PromptMergeMode mode) => this(mode: mode);

  @override
  PromptLayer checksum(String? checksum) => this(checksum: checksum);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromptLayer(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromptLayer(...).copyWith(id: 12, name: "My name")
  /// ````
  PromptLayer call({
    Object? level = const $CopyWithPlaceholder(),
    Object? overrideId = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
    Object? mode = const $CopyWithPlaceholder(),
    Object? checksum = const $CopyWithPlaceholder(),
  }) {
    return PromptLayer(
      level: level == const $CopyWithPlaceholder()
          ? _value.level
          // ignore: cast_nullable_to_non_nullable
          : level as PromptScopeKind,
      overrideId: overrideId == const $CopyWithPlaceholder()
          ? _value.overrideId
          // ignore: cast_nullable_to_non_nullable
          : overrideId as String,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as int?,
      mode: mode == const $CopyWithPlaceholder()
          ? _value.mode
          // ignore: cast_nullable_to_non_nullable
          : mode as PromptMergeMode,
      checksum: checksum == const $CopyWithPlaceholder()
          ? _value.checksum
          // ignore: cast_nullable_to_non_nullable
          : checksum as String?,
    );
  }
}

extension $PromptLayerCopyWith on PromptLayer {
  /// Returns a callable class that can be used as follows: `instanceOfPromptLayer.copyWith(...)` or like so:`instanceOfPromptLayer.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PromptLayerCWProxy get copyWith => _$PromptLayerCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PromptLayer _$PromptLayerFromJson(Map<String, dynamic> json) =>
    $checkedCreate('PromptLayer', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['level', 'override_id', 'mode']);
      final val = PromptLayer(
        level: $checkedConvert(
          'level',
          (v) => $enumDecode(_$PromptScopeKindEnumMap, v),
        ),
        overrideId: $checkedConvert('override_id', (v) => v as String),
        version: $checkedConvert('version', (v) => (v as num?)?.toInt()),
        mode: $checkedConvert(
          'mode',
          (v) => $enumDecode(_$PromptMergeModeEnumMap, v),
        ),
        checksum: $checkedConvert('checksum', (v) => v as String?),
      );
      return val;
    }, fieldKeyMap: const {'overrideId': 'override_id'});

Map<String, dynamic> _$PromptLayerToJson(PromptLayer instance) =>
    <String, dynamic>{
      'level': _$PromptScopeKindEnumMap[instance.level]!,
      'override_id': instance.overrideId,
      'version': ?instance.version,
      'mode': _$PromptMergeModeEnumMap[instance.mode]!,
      'checksum': ?instance.checksum,
    };

const _$PromptScopeKindEnumMap = {
  PromptScopeKind.platform: 'platform',
  PromptScopeKind.account: 'account',
  PromptScopeKind.bot: 'bot',
  PromptScopeKind.channel: 'channel',
  PromptScopeKind.board: 'board',
  PromptScopeKind.routine: 'routine',
  PromptScopeKind.task: 'task',
};

const _$PromptMergeModeEnumMap = {
  PromptMergeMode.replace: 'replace',
  PromptMergeMode.append: 'append',
  PromptMergeMode.prepend: 'prepend',
  PromptMergeMode.disable: 'disable',
};

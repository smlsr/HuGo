// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'plugin_install.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PluginInstallCWProxy {
  PluginInstall name(String? name);

  PluginInstall version(String? version);

  PluginInstall digest(String? digest);

  PluginInstall publisher(String? publisher);

  PluginInstall signatureOk(bool? signatureOk);

  PluginInstall consent(Object? consent);

  PluginInstall installedAt(DateTime? installedAt);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PluginInstall(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PluginInstall(...).copyWith(id: 12, name: "My name")
  /// ````
  PluginInstall call({
    String? name,
    String? version,
    String? digest,
    String? publisher,
    bool? signatureOk,
    Object? consent,
    DateTime? installedAt,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPluginInstall.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPluginInstall.copyWith.fieldName(...)`
class _$PluginInstallCWProxyImpl implements _$PluginInstallCWProxy {
  const _$PluginInstallCWProxyImpl(this._value);

  final PluginInstall _value;

  @override
  PluginInstall name(String? name) => this(name: name);

  @override
  PluginInstall version(String? version) => this(version: version);

  @override
  PluginInstall digest(String? digest) => this(digest: digest);

  @override
  PluginInstall publisher(String? publisher) => this(publisher: publisher);

  @override
  PluginInstall signatureOk(bool? signatureOk) =>
      this(signatureOk: signatureOk);

  @override
  PluginInstall consent(Object? consent) => this(consent: consent);

  @override
  PluginInstall installedAt(DateTime? installedAt) =>
      this(installedAt: installedAt);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PluginInstall(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PluginInstall(...).copyWith(id: 12, name: "My name")
  /// ````
  PluginInstall call({
    Object? name = const $CopyWithPlaceholder(),
    Object? version = const $CopyWithPlaceholder(),
    Object? digest = const $CopyWithPlaceholder(),
    Object? publisher = const $CopyWithPlaceholder(),
    Object? signatureOk = const $CopyWithPlaceholder(),
    Object? consent = const $CopyWithPlaceholder(),
    Object? installedAt = const $CopyWithPlaceholder(),
  }) {
    return PluginInstall(
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String?,
      version: version == const $CopyWithPlaceholder()
          ? _value.version
          // ignore: cast_nullable_to_non_nullable
          : version as String?,
      digest: digest == const $CopyWithPlaceholder()
          ? _value.digest
          // ignore: cast_nullable_to_non_nullable
          : digest as String?,
      publisher: publisher == const $CopyWithPlaceholder()
          ? _value.publisher
          // ignore: cast_nullable_to_non_nullable
          : publisher as String?,
      signatureOk: signatureOk == const $CopyWithPlaceholder()
          ? _value.signatureOk
          // ignore: cast_nullable_to_non_nullable
          : signatureOk as bool?,
      consent: consent == const $CopyWithPlaceholder()
          ? _value.consent
          // ignore: cast_nullable_to_non_nullable
          : consent as Object?,
      installedAt: installedAt == const $CopyWithPlaceholder()
          ? _value.installedAt
          // ignore: cast_nullable_to_non_nullable
          : installedAt as DateTime?,
    );
  }
}

extension $PluginInstallCopyWith on PluginInstall {
  /// Returns a callable class that can be used as follows: `instanceOfPluginInstall.copyWith(...)` or like so:`instanceOfPluginInstall.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PluginInstallCWProxy get copyWith => _$PluginInstallCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PluginInstall _$PluginInstallFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'PluginInstall',
      json,
      ($checkedConvert) {
        final val = PluginInstall(
          name: $checkedConvert('name', (v) => v as String?),
          version: $checkedConvert('version', (v) => v as String?),
          digest: $checkedConvert('digest', (v) => v as String?),
          publisher: $checkedConvert('publisher', (v) => v as String?),
          signatureOk: $checkedConvert('signature_ok', (v) => v as bool?),
          consent: $checkedConvert('consent', (v) => v),
          installedAt: $checkedConvert(
            'installed_at',
            (v) => v == null ? null : DateTime.parse(v as String),
          ),
        );
        return val;
      },
      fieldKeyMap: const {
        'signatureOk': 'signature_ok',
        'installedAt': 'installed_at',
      },
    );

Map<String, dynamic> _$PluginInstallToJson(PluginInstall instance) =>
    <String, dynamic>{
      'name': ?instance.name,
      'version': ?instance.version,
      'digest': ?instance.digest,
      'publisher': ?instance.publisher,
      'signature_ok': ?instance.signatureOk,
      'consent': ?instance.consent,
      'installed_at': ?instance.installedAt?.toIso8601String(),
    };

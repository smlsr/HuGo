// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'public_clients_catalog.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PublicClientsCatalogCWProxy {
  PublicClientsCatalog macos(PublicClientRelease macos);

  PublicClientsCatalog windows(PublicClientRelease windows);

  PublicClientsCatalog linux(PublicClientRelease linux);

  PublicClientsCatalog ios(PublicClientRelease ios);

  PublicClientsCatalog android(PublicClientRelease android);

  PublicClientsCatalog extension_(PublicClientRelease extension_);

  PublicClientsCatalog cli(PublicClientRelease cli);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PublicClientsCatalog(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PublicClientsCatalog(...).copyWith(id: 12, name: "My name")
  /// ````
  PublicClientsCatalog call({
    PublicClientRelease macos,
    PublicClientRelease windows,
    PublicClientRelease linux,
    PublicClientRelease ios,
    PublicClientRelease android,
    PublicClientRelease extension_,
    PublicClientRelease cli,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPublicClientsCatalog.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPublicClientsCatalog.copyWith.fieldName(...)`
class _$PublicClientsCatalogCWProxyImpl
    implements _$PublicClientsCatalogCWProxy {
  const _$PublicClientsCatalogCWProxyImpl(this._value);

  final PublicClientsCatalog _value;

  @override
  PublicClientsCatalog macos(PublicClientRelease macos) => this(macos: macos);

  @override
  PublicClientsCatalog windows(PublicClientRelease windows) =>
      this(windows: windows);

  @override
  PublicClientsCatalog linux(PublicClientRelease linux) => this(linux: linux);

  @override
  PublicClientsCatalog ios(PublicClientRelease ios) => this(ios: ios);

  @override
  PublicClientsCatalog android(PublicClientRelease android) =>
      this(android: android);

  @override
  PublicClientsCatalog extension_(PublicClientRelease extension_) =>
      this(extension_: extension_);

  @override
  PublicClientsCatalog cli(PublicClientRelease cli) => this(cli: cli);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PublicClientsCatalog(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PublicClientsCatalog(...).copyWith(id: 12, name: "My name")
  /// ````
  PublicClientsCatalog call({
    Object? macos = const $CopyWithPlaceholder(),
    Object? windows = const $CopyWithPlaceholder(),
    Object? linux = const $CopyWithPlaceholder(),
    Object? ios = const $CopyWithPlaceholder(),
    Object? android = const $CopyWithPlaceholder(),
    Object? extension_ = const $CopyWithPlaceholder(),
    Object? cli = const $CopyWithPlaceholder(),
  }) {
    return PublicClientsCatalog(
      macos: macos == const $CopyWithPlaceholder()
          ? _value.macos
          // ignore: cast_nullable_to_non_nullable
          : macos as PublicClientRelease,
      windows: windows == const $CopyWithPlaceholder()
          ? _value.windows
          // ignore: cast_nullable_to_non_nullable
          : windows as PublicClientRelease,
      linux: linux == const $CopyWithPlaceholder()
          ? _value.linux
          // ignore: cast_nullable_to_non_nullable
          : linux as PublicClientRelease,
      ios: ios == const $CopyWithPlaceholder()
          ? _value.ios
          // ignore: cast_nullable_to_non_nullable
          : ios as PublicClientRelease,
      android: android == const $CopyWithPlaceholder()
          ? _value.android
          // ignore: cast_nullable_to_non_nullable
          : android as PublicClientRelease,
      extension_: extension_ == const $CopyWithPlaceholder()
          ? _value.extension_
          // ignore: cast_nullable_to_non_nullable
          : extension_ as PublicClientRelease,
      cli: cli == const $CopyWithPlaceholder()
          ? _value.cli
          // ignore: cast_nullable_to_non_nullable
          : cli as PublicClientRelease,
    );
  }
}

extension $PublicClientsCatalogCopyWith on PublicClientsCatalog {
  /// Returns a callable class that can be used as follows: `instanceOfPublicClientsCatalog.copyWith(...)` or like so:`instanceOfPublicClientsCatalog.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PublicClientsCatalogCWProxy get copyWith =>
      _$PublicClientsCatalogCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PublicClientsCatalog _$PublicClientsCatalogFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('PublicClientsCatalog', json, ($checkedConvert) {
  $checkKeys(
    json,
    requiredKeys: const [
      'macos',
      'windows',
      'linux',
      'ios',
      'android',
      'extension',
      'cli',
    ],
  );
  final val = PublicClientsCatalog(
    macos: $checkedConvert(
      'macos',
      (v) => PublicClientRelease.fromJson(v as Map<String, dynamic>),
    ),
    windows: $checkedConvert(
      'windows',
      (v) => PublicClientRelease.fromJson(v as Map<String, dynamic>),
    ),
    linux: $checkedConvert(
      'linux',
      (v) => PublicClientRelease.fromJson(v as Map<String, dynamic>),
    ),
    ios: $checkedConvert(
      'ios',
      (v) => PublicClientRelease.fromJson(v as Map<String, dynamic>),
    ),
    android: $checkedConvert(
      'android',
      (v) => PublicClientRelease.fromJson(v as Map<String, dynamic>),
    ),
    extension_: $checkedConvert(
      'extension',
      (v) => PublicClientRelease.fromJson(v as Map<String, dynamic>),
    ),
    cli: $checkedConvert(
      'cli',
      (v) => PublicClientRelease.fromJson(v as Map<String, dynamic>),
    ),
  );
  return val;
}, fieldKeyMap: const {'extension_': 'extension'});

Map<String, dynamic> _$PublicClientsCatalogToJson(
  PublicClientsCatalog instance,
) => <String, dynamic>{
  'macos': instance.macos.toJson(),
  'windows': instance.windows.toJson(),
  'linux': instance.linux.toJson(),
  'ios': instance.ios.toJson(),
  'android': instance.android.toJson(),
  'extension': instance.extension_.toJson(),
  'cli': instance.cli.toJson(),
};

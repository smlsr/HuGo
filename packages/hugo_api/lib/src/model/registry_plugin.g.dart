// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'registry_plugin.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$RegistryPluginCWProxy {
  RegistryPlugin name(String? name);

  RegistryPlugin publisherId(String? publisherId);

  RegistryPlugin description(String? description);

  RegistryPlugin keywords(Object? keywords);

  RegistryPlugin listing(String? listing);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RegistryPlugin(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RegistryPlugin(...).copyWith(id: 12, name: "My name")
  /// ````
  RegistryPlugin call({
    String? name,
    String? publisherId,
    String? description,
    Object? keywords,
    String? listing,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfRegistryPlugin.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfRegistryPlugin.copyWith.fieldName(...)`
class _$RegistryPluginCWProxyImpl implements _$RegistryPluginCWProxy {
  const _$RegistryPluginCWProxyImpl(this._value);

  final RegistryPlugin _value;

  @override
  RegistryPlugin name(String? name) => this(name: name);

  @override
  RegistryPlugin publisherId(String? publisherId) =>
      this(publisherId: publisherId);

  @override
  RegistryPlugin description(String? description) =>
      this(description: description);

  @override
  RegistryPlugin keywords(Object? keywords) => this(keywords: keywords);

  @override
  RegistryPlugin listing(String? listing) => this(listing: listing);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RegistryPlugin(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RegistryPlugin(...).copyWith(id: 12, name: "My name")
  /// ````
  RegistryPlugin call({
    Object? name = const $CopyWithPlaceholder(),
    Object? publisherId = const $CopyWithPlaceholder(),
    Object? description = const $CopyWithPlaceholder(),
    Object? keywords = const $CopyWithPlaceholder(),
    Object? listing = const $CopyWithPlaceholder(),
  }) {
    return RegistryPlugin(
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String?,
      publisherId: publisherId == const $CopyWithPlaceholder()
          ? _value.publisherId
          // ignore: cast_nullable_to_non_nullable
          : publisherId as String?,
      description: description == const $CopyWithPlaceholder()
          ? _value.description
          // ignore: cast_nullable_to_non_nullable
          : description as String?,
      keywords: keywords == const $CopyWithPlaceholder()
          ? _value.keywords
          // ignore: cast_nullable_to_non_nullable
          : keywords as Object?,
      listing: listing == const $CopyWithPlaceholder()
          ? _value.listing
          // ignore: cast_nullable_to_non_nullable
          : listing as String?,
    );
  }
}

extension $RegistryPluginCopyWith on RegistryPlugin {
  /// Returns a callable class that can be used as follows: `instanceOfRegistryPlugin.copyWith(...)` or like so:`instanceOfRegistryPlugin.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$RegistryPluginCWProxy get copyWith => _$RegistryPluginCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

RegistryPlugin _$RegistryPluginFromJson(Map<String, dynamic> json) =>
    $checkedCreate('RegistryPlugin', json, ($checkedConvert) {
      final val = RegistryPlugin(
        name: $checkedConvert('name', (v) => v as String?),
        publisherId: $checkedConvert('publisher_id', (v) => v as String?),
        description: $checkedConvert('description', (v) => v as String?),
        keywords: $checkedConvert('keywords', (v) => v),
        listing: $checkedConvert('listing', (v) => v as String?),
      );
      return val;
    }, fieldKeyMap: const {'publisherId': 'publisher_id'});

Map<String, dynamic> _$RegistryPluginToJson(RegistryPlugin instance) =>
    <String, dynamic>{
      'name': ?instance.name,
      'publisher_id': ?instance.publisherId,
      'description': ?instance.description,
      'keywords': ?instance.keywords,
      'listing': ?instance.listing,
    };

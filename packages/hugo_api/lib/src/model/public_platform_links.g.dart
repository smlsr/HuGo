// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'public_platform_links.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PublicPlatformLinksCWProxy {
  PublicPlatformLinks portalUrl(String portalUrl);

  PublicPlatformLinks loginUrl(String loginUrl);

  PublicPlatformLinks signupUrl(String signupUrl);

  PublicPlatformLinks statusPageUrl(String statusPageUrl);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PublicPlatformLinks(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PublicPlatformLinks(...).copyWith(id: 12, name: "My name")
  /// ````
  PublicPlatformLinks call({
    String portalUrl,
    String loginUrl,
    String signupUrl,
    String statusPageUrl,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPublicPlatformLinks.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPublicPlatformLinks.copyWith.fieldName(...)`
class _$PublicPlatformLinksCWProxyImpl implements _$PublicPlatformLinksCWProxy {
  const _$PublicPlatformLinksCWProxyImpl(this._value);

  final PublicPlatformLinks _value;

  @override
  PublicPlatformLinks portalUrl(String portalUrl) => this(portalUrl: portalUrl);

  @override
  PublicPlatformLinks loginUrl(String loginUrl) => this(loginUrl: loginUrl);

  @override
  PublicPlatformLinks signupUrl(String signupUrl) => this(signupUrl: signupUrl);

  @override
  PublicPlatformLinks statusPageUrl(String statusPageUrl) =>
      this(statusPageUrl: statusPageUrl);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PublicPlatformLinks(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PublicPlatformLinks(...).copyWith(id: 12, name: "My name")
  /// ````
  PublicPlatformLinks call({
    Object? portalUrl = const $CopyWithPlaceholder(),
    Object? loginUrl = const $CopyWithPlaceholder(),
    Object? signupUrl = const $CopyWithPlaceholder(),
    Object? statusPageUrl = const $CopyWithPlaceholder(),
  }) {
    return PublicPlatformLinks(
      portalUrl: portalUrl == const $CopyWithPlaceholder()
          ? _value.portalUrl
          // ignore: cast_nullable_to_non_nullable
          : portalUrl as String,
      loginUrl: loginUrl == const $CopyWithPlaceholder()
          ? _value.loginUrl
          // ignore: cast_nullable_to_non_nullable
          : loginUrl as String,
      signupUrl: signupUrl == const $CopyWithPlaceholder()
          ? _value.signupUrl
          // ignore: cast_nullable_to_non_nullable
          : signupUrl as String,
      statusPageUrl: statusPageUrl == const $CopyWithPlaceholder()
          ? _value.statusPageUrl
          // ignore: cast_nullable_to_non_nullable
          : statusPageUrl as String,
    );
  }
}

extension $PublicPlatformLinksCopyWith on PublicPlatformLinks {
  /// Returns a callable class that can be used as follows: `instanceOfPublicPlatformLinks.copyWith(...)` or like so:`instanceOfPublicPlatformLinks.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PublicPlatformLinksCWProxy get copyWith =>
      _$PublicPlatformLinksCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PublicPlatformLinks _$PublicPlatformLinksFromJson(Map<String, dynamic> json) =>
    $checkedCreate('PublicPlatformLinks', json, ($checkedConvert) {
      $checkKeys(
        json,
        requiredKeys: const [
          'portalUrl',
          'loginUrl',
          'signupUrl',
          'statusPageUrl',
        ],
      );
      final val = PublicPlatformLinks(
        portalUrl: $checkedConvert('portalUrl', (v) => v as String),
        loginUrl: $checkedConvert('loginUrl', (v) => v as String),
        signupUrl: $checkedConvert('signupUrl', (v) => v as String),
        statusPageUrl: $checkedConvert('statusPageUrl', (v) => v as String),
      );
      return val;
    });

Map<String, dynamic> _$PublicPlatformLinksToJson(
  PublicPlatformLinks instance,
) => <String, dynamic>{
  'portalUrl': instance.portalUrl,
  'loginUrl': instance.loginUrl,
  'signupUrl': instance.signupUrl,
  'statusPageUrl': instance.statusPageUrl,
};

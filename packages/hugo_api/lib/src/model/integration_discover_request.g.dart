// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'integration_discover_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$IntegrationDiscoverRequestCWProxy {
  IntegrationDiscoverRequest domain(String domain);

  IntegrationDiscoverRequest botId(String? botId);

  IntegrationDiscoverRequest url(String? url);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `IntegrationDiscoverRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// IntegrationDiscoverRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  IntegrationDiscoverRequest call({String domain, String? botId, String? url});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfIntegrationDiscoverRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfIntegrationDiscoverRequest.copyWith.fieldName(...)`
class _$IntegrationDiscoverRequestCWProxyImpl
    implements _$IntegrationDiscoverRequestCWProxy {
  const _$IntegrationDiscoverRequestCWProxyImpl(this._value);

  final IntegrationDiscoverRequest _value;

  @override
  IntegrationDiscoverRequest domain(String domain) => this(domain: domain);

  @override
  IntegrationDiscoverRequest botId(String? botId) => this(botId: botId);

  @override
  IntegrationDiscoverRequest url(String? url) => this(url: url);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `IntegrationDiscoverRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// IntegrationDiscoverRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  IntegrationDiscoverRequest call({
    Object? domain = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? url = const $CopyWithPlaceholder(),
  }) {
    return IntegrationDiscoverRequest(
      domain: domain == const $CopyWithPlaceholder()
          ? _value.domain
          // ignore: cast_nullable_to_non_nullable
          : domain as String,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String?,
      url: url == const $CopyWithPlaceholder()
          ? _value.url
          // ignore: cast_nullable_to_non_nullable
          : url as String?,
    );
  }
}

extension $IntegrationDiscoverRequestCopyWith on IntegrationDiscoverRequest {
  /// Returns a callable class that can be used as follows: `instanceOfIntegrationDiscoverRequest.copyWith(...)` or like so:`instanceOfIntegrationDiscoverRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$IntegrationDiscoverRequestCWProxy get copyWith =>
      _$IntegrationDiscoverRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

IntegrationDiscoverRequest _$IntegrationDiscoverRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('IntegrationDiscoverRequest', json, ($checkedConvert) {
  $checkKeys(json, requiredKeys: const ['domain']);
  final val = IntegrationDiscoverRequest(
    domain: $checkedConvert('domain', (v) => v as String),
    botId: $checkedConvert('bot_id', (v) => v as String?),
    url: $checkedConvert('url', (v) => v as String?),
  );
  return val;
}, fieldKeyMap: const {'botId': 'bot_id'});

Map<String, dynamic> _$IntegrationDiscoverRequestToJson(
  IntegrationDiscoverRequest instance,
) => <String, dynamic>{
  'domain': instance.domain,
  'bot_id': ?instance.botId,
  'url': ?instance.url,
};

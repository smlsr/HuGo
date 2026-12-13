// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'agent_endpoint.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$AgentEndpointCWProxy {
  AgentEndpoint address(String address);

  AgentEndpoint botId(String botId);

  AgentEndpoint taskSlug(String? taskSlug);

  AgentEndpoint accountId(String? accountId);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AgentEndpoint(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AgentEndpoint(...).copyWith(id: 12, name: "My name")
  /// ````
  AgentEndpoint call({
    String address,
    String botId,
    String? taskSlug,
    String? accountId,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfAgentEndpoint.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfAgentEndpoint.copyWith.fieldName(...)`
class _$AgentEndpointCWProxyImpl implements _$AgentEndpointCWProxy {
  const _$AgentEndpointCWProxyImpl(this._value);

  final AgentEndpoint _value;

  @override
  AgentEndpoint address(String address) => this(address: address);

  @override
  AgentEndpoint botId(String botId) => this(botId: botId);

  @override
  AgentEndpoint taskSlug(String? taskSlug) => this(taskSlug: taskSlug);

  @override
  AgentEndpoint accountId(String? accountId) => this(accountId: accountId);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AgentEndpoint(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AgentEndpoint(...).copyWith(id: 12, name: "My name")
  /// ````
  AgentEndpoint call({
    Object? address = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? taskSlug = const $CopyWithPlaceholder(),
    Object? accountId = const $CopyWithPlaceholder(),
  }) {
    return AgentEndpoint(
      address: address == const $CopyWithPlaceholder()
          ? _value.address
          // ignore: cast_nullable_to_non_nullable
          : address as String,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String,
      taskSlug: taskSlug == const $CopyWithPlaceholder()
          ? _value.taskSlug
          // ignore: cast_nullable_to_non_nullable
          : taskSlug as String?,
      accountId: accountId == const $CopyWithPlaceholder()
          ? _value.accountId
          // ignore: cast_nullable_to_non_nullable
          : accountId as String?,
    );
  }
}

extension $AgentEndpointCopyWith on AgentEndpoint {
  /// Returns a callable class that can be used as follows: `instanceOfAgentEndpoint.copyWith(...)` or like so:`instanceOfAgentEndpoint.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$AgentEndpointCWProxy get copyWith => _$AgentEndpointCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

AgentEndpoint _$AgentEndpointFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'AgentEndpoint',
      json,
      ($checkedConvert) {
        $checkKeys(json, requiredKeys: const ['address', 'bot_id']);
        final val = AgentEndpoint(
          address: $checkedConvert('address', (v) => v as String),
          botId: $checkedConvert('bot_id', (v) => v as String),
          taskSlug: $checkedConvert('task_slug', (v) => v as String?),
          accountId: $checkedConvert('account_id', (v) => v as String?),
        );
        return val;
      },
      fieldKeyMap: const {
        'botId': 'bot_id',
        'taskSlug': 'task_slug',
        'accountId': 'account_id',
      },
    );

Map<String, dynamic> _$AgentEndpointToJson(AgentEndpoint instance) =>
    <String, dynamic>{
      'address': instance.address,
      'bot_id': instance.botId,
      'task_slug': ?instance.taskSlug,
      'account_id': ?instance.accountId,
    };

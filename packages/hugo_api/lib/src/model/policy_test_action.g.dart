// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'policy_test_action.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PolicyTestActionCWProxy {
  PolicyTestAction kind(String? kind);

  PolicyTestAction tool(String? tool);

  PolicyTestAction site(String? site);

  PolicyTestAction target(String? target);

  PolicyTestAction recipients(List<String>? recipients);

  PolicyTestAction amountUsd(double? amountUsd);

  PolicyTestAction bot(String? bot);

  PolicyTestAction origin(String? origin);

  PolicyTestAction tainted(bool? tainted);

  PolicyTestAction browserBackend(String? browserBackend);

  PolicyTestAction browserTier(String? browserTier);

  PolicyTestAction routingMode(String? routingMode);

  PolicyTestAction args(Map<String, Object?>? args);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PolicyTestAction(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PolicyTestAction(...).copyWith(id: 12, name: "My name")
  /// ````
  PolicyTestAction call({
    String? kind,
    String? tool,
    String? site,
    String? target,
    List<String>? recipients,
    double? amountUsd,
    String? bot,
    String? origin,
    bool? tainted,
    String? browserBackend,
    String? browserTier,
    String? routingMode,
    Map<String, Object?>? args,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPolicyTestAction.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPolicyTestAction.copyWith.fieldName(...)`
class _$PolicyTestActionCWProxyImpl implements _$PolicyTestActionCWProxy {
  const _$PolicyTestActionCWProxyImpl(this._value);

  final PolicyTestAction _value;

  @override
  PolicyTestAction kind(String? kind) => this(kind: kind);

  @override
  PolicyTestAction tool(String? tool) => this(tool: tool);

  @override
  PolicyTestAction site(String? site) => this(site: site);

  @override
  PolicyTestAction target(String? target) => this(target: target);

  @override
  PolicyTestAction recipients(List<String>? recipients) =>
      this(recipients: recipients);

  @override
  PolicyTestAction amountUsd(double? amountUsd) => this(amountUsd: amountUsd);

  @override
  PolicyTestAction bot(String? bot) => this(bot: bot);

  @override
  PolicyTestAction origin(String? origin) => this(origin: origin);

  @override
  PolicyTestAction tainted(bool? tainted) => this(tainted: tainted);

  @override
  PolicyTestAction browserBackend(String? browserBackend) =>
      this(browserBackend: browserBackend);

  @override
  PolicyTestAction browserTier(String? browserTier) =>
      this(browserTier: browserTier);

  @override
  PolicyTestAction routingMode(String? routingMode) =>
      this(routingMode: routingMode);

  @override
  PolicyTestAction args(Map<String, Object?>? args) => this(args: args);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PolicyTestAction(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PolicyTestAction(...).copyWith(id: 12, name: "My name")
  /// ````
  PolicyTestAction call({
    Object? kind = const $CopyWithPlaceholder(),
    Object? tool = const $CopyWithPlaceholder(),
    Object? site = const $CopyWithPlaceholder(),
    Object? target = const $CopyWithPlaceholder(),
    Object? recipients = const $CopyWithPlaceholder(),
    Object? amountUsd = const $CopyWithPlaceholder(),
    Object? bot = const $CopyWithPlaceholder(),
    Object? origin = const $CopyWithPlaceholder(),
    Object? tainted = const $CopyWithPlaceholder(),
    Object? browserBackend = const $CopyWithPlaceholder(),
    Object? browserTier = const $CopyWithPlaceholder(),
    Object? routingMode = const $CopyWithPlaceholder(),
    Object? args = const $CopyWithPlaceholder(),
  }) {
    return PolicyTestAction(
      kind: kind == const $CopyWithPlaceholder()
          ? _value.kind
          // ignore: cast_nullable_to_non_nullable
          : kind as String?,
      tool: tool == const $CopyWithPlaceholder()
          ? _value.tool
          // ignore: cast_nullable_to_non_nullable
          : tool as String?,
      site: site == const $CopyWithPlaceholder()
          ? _value.site
          // ignore: cast_nullable_to_non_nullable
          : site as String?,
      target: target == const $CopyWithPlaceholder()
          ? _value.target
          // ignore: cast_nullable_to_non_nullable
          : target as String?,
      recipients: recipients == const $CopyWithPlaceholder()
          ? _value.recipients
          // ignore: cast_nullable_to_non_nullable
          : recipients as List<String>?,
      amountUsd: amountUsd == const $CopyWithPlaceholder()
          ? _value.amountUsd
          // ignore: cast_nullable_to_non_nullable
          : amountUsd as double?,
      bot: bot == const $CopyWithPlaceholder()
          ? _value.bot
          // ignore: cast_nullable_to_non_nullable
          : bot as String?,
      origin: origin == const $CopyWithPlaceholder()
          ? _value.origin
          // ignore: cast_nullable_to_non_nullable
          : origin as String?,
      tainted: tainted == const $CopyWithPlaceholder()
          ? _value.tainted
          // ignore: cast_nullable_to_non_nullable
          : tainted as bool?,
      browserBackend: browserBackend == const $CopyWithPlaceholder()
          ? _value.browserBackend
          // ignore: cast_nullable_to_non_nullable
          : browserBackend as String?,
      browserTier: browserTier == const $CopyWithPlaceholder()
          ? _value.browserTier
          // ignore: cast_nullable_to_non_nullable
          : browserTier as String?,
      routingMode: routingMode == const $CopyWithPlaceholder()
          ? _value.routingMode
          // ignore: cast_nullable_to_non_nullable
          : routingMode as String?,
      args: args == const $CopyWithPlaceholder()
          ? _value.args
          // ignore: cast_nullable_to_non_nullable
          : args as Map<String, Object?>?,
    );
  }
}

extension $PolicyTestActionCopyWith on PolicyTestAction {
  /// Returns a callable class that can be used as follows: `instanceOfPolicyTestAction.copyWith(...)` or like so:`instanceOfPolicyTestAction.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PolicyTestActionCWProxy get copyWith => _$PolicyTestActionCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PolicyTestAction _$PolicyTestActionFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PolicyTestAction',
  json,
  ($checkedConvert) {
    final val = PolicyTestAction(
      kind: $checkedConvert('kind', (v) => v as String?),
      tool: $checkedConvert('tool', (v) => v as String?),
      site: $checkedConvert('site', (v) => v as String?),
      target: $checkedConvert('target', (v) => v as String?),
      recipients: $checkedConvert(
        'recipients',
        (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
      ),
      amountUsd: $checkedConvert('amount_usd', (v) => (v as num?)?.toDouble()),
      bot: $checkedConvert('bot', (v) => v as String?),
      origin: $checkedConvert('origin', (v) => v as String?),
      tainted: $checkedConvert('tainted', (v) => v as bool?),
      browserBackend: $checkedConvert('browser_backend', (v) => v as String?),
      browserTier: $checkedConvert('browser_tier', (v) => v as String?),
      routingMode: $checkedConvert('routing_mode', (v) => v as String?),
      args: $checkedConvert('args', (v) => v as Map<String, dynamic>?),
    );
    return val;
  },
  fieldKeyMap: const {
    'amountUsd': 'amount_usd',
    'browserBackend': 'browser_backend',
    'browserTier': 'browser_tier',
    'routingMode': 'routing_mode',
  },
);

Map<String, dynamic> _$PolicyTestActionToJson(PolicyTestAction instance) =>
    <String, dynamic>{
      'kind': ?instance.kind,
      'tool': ?instance.tool,
      'site': ?instance.site,
      'target': ?instance.target,
      'recipients': ?instance.recipients,
      'amount_usd': ?instance.amountUsd,
      'bot': ?instance.bot,
      'origin': ?instance.origin,
      'tainted': ?instance.tainted,
      'browser_backend': ?instance.browserBackend,
      'browser_tier': ?instance.browserTier,
      'routing_mode': ?instance.routingMode,
      'args': ?instance.args,
    };

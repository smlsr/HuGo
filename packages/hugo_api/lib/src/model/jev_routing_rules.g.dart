// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'jev_routing_rules.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$JevRoutingRulesCWProxy {
  JevRoutingRules preferByok(bool? preferByok);

  JevRoutingRules preferToolsModel(bool? preferToolsModel);

  JevRoutingRules preferReasoningModel(bool? preferReasoningModel);

  JevRoutingRules systemHint(String? systemHint);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `JevRoutingRules(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// JevRoutingRules(...).copyWith(id: 12, name: "My name")
  /// ````
  JevRoutingRules call({
    bool? preferByok,
    bool? preferToolsModel,
    bool? preferReasoningModel,
    String? systemHint,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfJevRoutingRules.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfJevRoutingRules.copyWith.fieldName(...)`
class _$JevRoutingRulesCWProxyImpl implements _$JevRoutingRulesCWProxy {
  const _$JevRoutingRulesCWProxyImpl(this._value);

  final JevRoutingRules _value;

  @override
  JevRoutingRules preferByok(bool? preferByok) => this(preferByok: preferByok);

  @override
  JevRoutingRules preferToolsModel(bool? preferToolsModel) =>
      this(preferToolsModel: preferToolsModel);

  @override
  JevRoutingRules preferReasoningModel(bool? preferReasoningModel) =>
      this(preferReasoningModel: preferReasoningModel);

  @override
  JevRoutingRules systemHint(String? systemHint) =>
      this(systemHint: systemHint);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `JevRoutingRules(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// JevRoutingRules(...).copyWith(id: 12, name: "My name")
  /// ````
  JevRoutingRules call({
    Object? preferByok = const $CopyWithPlaceholder(),
    Object? preferToolsModel = const $CopyWithPlaceholder(),
    Object? preferReasoningModel = const $CopyWithPlaceholder(),
    Object? systemHint = const $CopyWithPlaceholder(),
  }) {
    return JevRoutingRules(
      preferByok: preferByok == const $CopyWithPlaceholder()
          ? _value.preferByok
          // ignore: cast_nullable_to_non_nullable
          : preferByok as bool?,
      preferToolsModel: preferToolsModel == const $CopyWithPlaceholder()
          ? _value.preferToolsModel
          // ignore: cast_nullable_to_non_nullable
          : preferToolsModel as bool?,
      preferReasoningModel: preferReasoningModel == const $CopyWithPlaceholder()
          ? _value.preferReasoningModel
          // ignore: cast_nullable_to_non_nullable
          : preferReasoningModel as bool?,
      systemHint: systemHint == const $CopyWithPlaceholder()
          ? _value.systemHint
          // ignore: cast_nullable_to_non_nullable
          : systemHint as String?,
    );
  }
}

extension $JevRoutingRulesCopyWith on JevRoutingRules {
  /// Returns a callable class that can be used as follows: `instanceOfJevRoutingRules.copyWith(...)` or like so:`instanceOfJevRoutingRules.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$JevRoutingRulesCWProxy get copyWith => _$JevRoutingRulesCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

JevRoutingRules _$JevRoutingRulesFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'JevRoutingRules',
      json,
      ($checkedConvert) {
        final val = JevRoutingRules(
          preferByok: $checkedConvert('prefer_byok', (v) => v as bool?),
          preferToolsModel: $checkedConvert(
            'prefer_tools_model',
            (v) => v as bool?,
          ),
          preferReasoningModel: $checkedConvert(
            'prefer_reasoning_model',
            (v) => v as bool?,
          ),
          systemHint: $checkedConvert('system_hint', (v) => v as String?),
        );
        return val;
      },
      fieldKeyMap: const {
        'preferByok': 'prefer_byok',
        'preferToolsModel': 'prefer_tools_model',
        'preferReasoningModel': 'prefer_reasoning_model',
        'systemHint': 'system_hint',
      },
    );

Map<String, dynamic> _$JevRoutingRulesToJson(JevRoutingRules instance) =>
    <String, dynamic>{
      'prefer_byok': ?instance.preferByok,
      'prefer_tools_model': ?instance.preferToolsModel,
      'prefer_reasoning_model': ?instance.preferReasoningModel,
      'system_hint': ?instance.systemHint,
    };

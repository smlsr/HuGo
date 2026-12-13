// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'showcase_plan.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$ShowcasePlanCWProxy {
  ShowcasePlan templateId(String templateId);

  ShowcasePlan realm(ShowcaseRealm realm);

  ShowcasePlan headline(String headline);

  ShowcasePlan variables(Map<String, Object?> variables);

  ShowcasePlan prerequisites(List<ShowcasePrerequisite> prerequisites);

  ShowcasePlan tools(List<ShowcaseToolBinding> tools);

  ShowcasePlan steps(List<ShowcasePlanStep> steps);

  ShowcasePlan gaps(List<String> gaps);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcasePlan(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcasePlan(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcasePlan call({
    String templateId,
    ShowcaseRealm realm,
    String headline,
    Map<String, Object?> variables,
    List<ShowcasePrerequisite> prerequisites,
    List<ShowcaseToolBinding> tools,
    List<ShowcasePlanStep> steps,
    List<String> gaps,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfShowcasePlan.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfShowcasePlan.copyWith.fieldName(...)`
class _$ShowcasePlanCWProxyImpl implements _$ShowcasePlanCWProxy {
  const _$ShowcasePlanCWProxyImpl(this._value);

  final ShowcasePlan _value;

  @override
  ShowcasePlan templateId(String templateId) => this(templateId: templateId);

  @override
  ShowcasePlan realm(ShowcaseRealm realm) => this(realm: realm);

  @override
  ShowcasePlan headline(String headline) => this(headline: headline);

  @override
  ShowcasePlan variables(Map<String, Object?> variables) =>
      this(variables: variables);

  @override
  ShowcasePlan prerequisites(List<ShowcasePrerequisite> prerequisites) =>
      this(prerequisites: prerequisites);

  @override
  ShowcasePlan tools(List<ShowcaseToolBinding> tools) => this(tools: tools);

  @override
  ShowcasePlan steps(List<ShowcasePlanStep> steps) => this(steps: steps);

  @override
  ShowcasePlan gaps(List<String> gaps) => this(gaps: gaps);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `ShowcasePlan(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// ShowcasePlan(...).copyWith(id: 12, name: "My name")
  /// ````
  ShowcasePlan call({
    Object? templateId = const $CopyWithPlaceholder(),
    Object? realm = const $CopyWithPlaceholder(),
    Object? headline = const $CopyWithPlaceholder(),
    Object? variables = const $CopyWithPlaceholder(),
    Object? prerequisites = const $CopyWithPlaceholder(),
    Object? tools = const $CopyWithPlaceholder(),
    Object? steps = const $CopyWithPlaceholder(),
    Object? gaps = const $CopyWithPlaceholder(),
  }) {
    return ShowcasePlan(
      templateId: templateId == const $CopyWithPlaceholder()
          ? _value.templateId
          // ignore: cast_nullable_to_non_nullable
          : templateId as String,
      realm: realm == const $CopyWithPlaceholder()
          ? _value.realm
          // ignore: cast_nullable_to_non_nullable
          : realm as ShowcaseRealm,
      headline: headline == const $CopyWithPlaceholder()
          ? _value.headline
          // ignore: cast_nullable_to_non_nullable
          : headline as String,
      variables: variables == const $CopyWithPlaceholder()
          ? _value.variables
          // ignore: cast_nullable_to_non_nullable
          : variables as Map<String, Object?>,
      prerequisites: prerequisites == const $CopyWithPlaceholder()
          ? _value.prerequisites
          // ignore: cast_nullable_to_non_nullable
          : prerequisites as List<ShowcasePrerequisite>,
      tools: tools == const $CopyWithPlaceholder()
          ? _value.tools
          // ignore: cast_nullable_to_non_nullable
          : tools as List<ShowcaseToolBinding>,
      steps: steps == const $CopyWithPlaceholder()
          ? _value.steps
          // ignore: cast_nullable_to_non_nullable
          : steps as List<ShowcasePlanStep>,
      gaps: gaps == const $CopyWithPlaceholder()
          ? _value.gaps
          // ignore: cast_nullable_to_non_nullable
          : gaps as List<String>,
    );
  }
}

extension $ShowcasePlanCopyWith on ShowcasePlan {
  /// Returns a callable class that can be used as follows: `instanceOfShowcasePlan.copyWith(...)` or like so:`instanceOfShowcasePlan.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$ShowcasePlanCWProxy get copyWith => _$ShowcasePlanCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

ShowcasePlan _$ShowcasePlanFromJson(
  Map<String, dynamic> json,
) => $checkedCreate('ShowcasePlan', json, ($checkedConvert) {
  $checkKeys(
    json,
    requiredKeys: const [
      'template_id',
      'realm',
      'headline',
      'variables',
      'prerequisites',
      'tools',
      'steps',
      'gaps',
    ],
  );
  final val = ShowcasePlan(
    templateId: $checkedConvert('template_id', (v) => v as String),
    realm: $checkedConvert(
      'realm',
      (v) => $enumDecode(_$ShowcaseRealmEnumMap, v),
    ),
    headline: $checkedConvert('headline', (v) => v as String),
    variables: $checkedConvert('variables', (v) => v as Map<String, dynamic>),
    prerequisites: $checkedConvert(
      'prerequisites',
      (v) => (v as List<dynamic>)
          .map((e) => ShowcasePrerequisite.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
    tools: $checkedConvert(
      'tools',
      (v) => (v as List<dynamic>)
          .map((e) => ShowcaseToolBinding.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
    steps: $checkedConvert(
      'steps',
      (v) => (v as List<dynamic>)
          .map((e) => ShowcasePlanStep.fromJson(e as Map<String, dynamic>))
          .toList(),
    ),
    gaps: $checkedConvert(
      'gaps',
      (v) => (v as List<dynamic>).map((e) => e as String).toList(),
    ),
  );
  return val;
}, fieldKeyMap: const {'templateId': 'template_id'});

Map<String, dynamic> _$ShowcasePlanToJson(ShowcasePlan instance) =>
    <String, dynamic>{
      'template_id': instance.templateId,
      'realm': _$ShowcaseRealmEnumMap[instance.realm]!,
      'headline': instance.headline,
      'variables': instance.variables,
      'prerequisites': instance.prerequisites.map((e) => e.toJson()).toList(),
      'tools': instance.tools.map((e) => e.toJson()).toList(),
      'steps': instance.steps.map((e) => e.toJson()).toList(),
      'gaps': instance.gaps,
    };

const _$ShowcaseRealmEnumMap = {
  ShowcaseRealm.atHome: 'at_home',
  ShowcaseRealm.atWork: 'at_work',
  ShowcaseRealm.forBuilders: 'for_builders',
  ShowcaseRealm.forFounders: 'for_founders',
};

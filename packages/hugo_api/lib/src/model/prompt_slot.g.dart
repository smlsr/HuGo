// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'prompt_slot.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PromptSlotCWProxy {
  PromptSlot id(String id);

  PromptSlot stage(PromptStage stage);

  PromptSlot group(PromptSlotGroup group);

  PromptSlot placement(PromptPlacement placement);

  PromptSlot order(int? order);

  PromptSlot modelRole(PromptModelRole? modelRole);

  PromptSlot levels(List<PromptScopeKind> levels);

  PromptSlot locked(bool locked);

  PromptSlot maxBytes(int? maxBytes);

  PromptSlot defaultTemplate(String? defaultTemplate);

  PromptSlot vars(List<PromptSlotVar>? vars);

  PromptSlot outputSchema(Map<String, Object?>? outputSchema);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromptSlot(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromptSlot(...).copyWith(id: 12, name: "My name")
  /// ````
  PromptSlot call({
    String id,
    PromptStage stage,
    PromptSlotGroup group,
    PromptPlacement placement,
    int? order,
    PromptModelRole? modelRole,
    List<PromptScopeKind> levels,
    bool locked,
    int? maxBytes,
    String? defaultTemplate,
    List<PromptSlotVar>? vars,
    Map<String, Object?>? outputSchema,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPromptSlot.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPromptSlot.copyWith.fieldName(...)`
class _$PromptSlotCWProxyImpl implements _$PromptSlotCWProxy {
  const _$PromptSlotCWProxyImpl(this._value);

  final PromptSlot _value;

  @override
  PromptSlot id(String id) => this(id: id);

  @override
  PromptSlot stage(PromptStage stage) => this(stage: stage);

  @override
  PromptSlot group(PromptSlotGroup group) => this(group: group);

  @override
  PromptSlot placement(PromptPlacement placement) => this(placement: placement);

  @override
  PromptSlot order(int? order) => this(order: order);

  @override
  PromptSlot modelRole(PromptModelRole? modelRole) =>
      this(modelRole: modelRole);

  @override
  PromptSlot levels(List<PromptScopeKind> levels) => this(levels: levels);

  @override
  PromptSlot locked(bool locked) => this(locked: locked);

  @override
  PromptSlot maxBytes(int? maxBytes) => this(maxBytes: maxBytes);

  @override
  PromptSlot defaultTemplate(String? defaultTemplate) =>
      this(defaultTemplate: defaultTemplate);

  @override
  PromptSlot vars(List<PromptSlotVar>? vars) => this(vars: vars);

  @override
  PromptSlot outputSchema(Map<String, Object?>? outputSchema) =>
      this(outputSchema: outputSchema);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PromptSlot(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PromptSlot(...).copyWith(id: 12, name: "My name")
  /// ````
  PromptSlot call({
    Object? id = const $CopyWithPlaceholder(),
    Object? stage = const $CopyWithPlaceholder(),
    Object? group = const $CopyWithPlaceholder(),
    Object? placement = const $CopyWithPlaceholder(),
    Object? order = const $CopyWithPlaceholder(),
    Object? modelRole = const $CopyWithPlaceholder(),
    Object? levels = const $CopyWithPlaceholder(),
    Object? locked = const $CopyWithPlaceholder(),
    Object? maxBytes = const $CopyWithPlaceholder(),
    Object? defaultTemplate = const $CopyWithPlaceholder(),
    Object? vars = const $CopyWithPlaceholder(),
    Object? outputSchema = const $CopyWithPlaceholder(),
  }) {
    return PromptSlot(
      id: id == const $CopyWithPlaceholder()
          ? _value.id
          // ignore: cast_nullable_to_non_nullable
          : id as String,
      stage: stage == const $CopyWithPlaceholder()
          ? _value.stage
          // ignore: cast_nullable_to_non_nullable
          : stage as PromptStage,
      group: group == const $CopyWithPlaceholder()
          ? _value.group
          // ignore: cast_nullable_to_non_nullable
          : group as PromptSlotGroup,
      placement: placement == const $CopyWithPlaceholder()
          ? _value.placement
          // ignore: cast_nullable_to_non_nullable
          : placement as PromptPlacement,
      order: order == const $CopyWithPlaceholder()
          ? _value.order
          // ignore: cast_nullable_to_non_nullable
          : order as int?,
      modelRole: modelRole == const $CopyWithPlaceholder()
          ? _value.modelRole
          // ignore: cast_nullable_to_non_nullable
          : modelRole as PromptModelRole?,
      levels: levels == const $CopyWithPlaceholder()
          ? _value.levels
          // ignore: cast_nullable_to_non_nullable
          : levels as List<PromptScopeKind>,
      locked: locked == const $CopyWithPlaceholder()
          ? _value.locked
          // ignore: cast_nullable_to_non_nullable
          : locked as bool,
      maxBytes: maxBytes == const $CopyWithPlaceholder()
          ? _value.maxBytes
          // ignore: cast_nullable_to_non_nullable
          : maxBytes as int?,
      defaultTemplate: defaultTemplate == const $CopyWithPlaceholder()
          ? _value.defaultTemplate
          // ignore: cast_nullable_to_non_nullable
          : defaultTemplate as String?,
      vars: vars == const $CopyWithPlaceholder()
          ? _value.vars
          // ignore: cast_nullable_to_non_nullable
          : vars as List<PromptSlotVar>?,
      outputSchema: outputSchema == const $CopyWithPlaceholder()
          ? _value.outputSchema
          // ignore: cast_nullable_to_non_nullable
          : outputSchema as Map<String, Object?>?,
    );
  }
}

extension $PromptSlotCopyWith on PromptSlot {
  /// Returns a callable class that can be used as follows: `instanceOfPromptSlot.copyWith(...)` or like so:`instanceOfPromptSlot.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PromptSlotCWProxy get copyWith => _$PromptSlotCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PromptSlot _$PromptSlotFromJson(Map<String, dynamic> json) => $checkedCreate(
  'PromptSlot',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'id',
        'stage',
        'group',
        'placement',
        'levels',
        'locked',
      ],
    );
    final val = PromptSlot(
      id: $checkedConvert('id', (v) => v as String),
      stage: $checkedConvert(
        'stage',
        (v) => $enumDecode(_$PromptStageEnumMap, v),
      ),
      group: $checkedConvert(
        'group',
        (v) => $enumDecode(_$PromptSlotGroupEnumMap, v),
      ),
      placement: $checkedConvert(
        'placement',
        (v) => $enumDecode(_$PromptPlacementEnumMap, v),
      ),
      order: $checkedConvert('order', (v) => (v as num?)?.toInt()),
      modelRole: $checkedConvert(
        'model_role',
        (v) => $enumDecodeNullable(_$PromptModelRoleEnumMap, v),
      ),
      levels: $checkedConvert(
        'levels',
        (v) => (v as List<dynamic>)
            .map((e) => $enumDecode(_$PromptScopeKindEnumMap, e))
            .toList(),
      ),
      locked: $checkedConvert('locked', (v) => v as bool),
      maxBytes: $checkedConvert('max_bytes', (v) => (v as num?)?.toInt()),
      defaultTemplate: $checkedConvert('default_template', (v) => v as String?),
      vars: $checkedConvert(
        'vars',
        (v) => (v as List<dynamic>?)
            ?.map((e) => PromptSlotVar.fromJson(e as Map<String, dynamic>))
            .toList(),
      ),
      outputSchema: $checkedConvert(
        'output_schema',
        (v) => v as Map<String, dynamic>?,
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'modelRole': 'model_role',
    'maxBytes': 'max_bytes',
    'defaultTemplate': 'default_template',
    'outputSchema': 'output_schema',
  },
);

Map<String, dynamic> _$PromptSlotToJson(
  PromptSlot instance,
) => <String, dynamic>{
  'id': instance.id,
  'stage': _$PromptStageEnumMap[instance.stage]!,
  'group': _$PromptSlotGroupEnumMap[instance.group]!,
  'placement': _$PromptPlacementEnumMap[instance.placement]!,
  'order': ?instance.order,
  'model_role': ?_$PromptModelRoleEnumMap[instance.modelRole],
  'levels': instance.levels.map((e) => _$PromptScopeKindEnumMap[e]!).toList(),
  'locked': instance.locked,
  'max_bytes': ?instance.maxBytes,
  'default_template': ?instance.defaultTemplate,
  'vars': ?instance.vars?.map((e) => e.toJson()).toList(),
  'output_schema': ?instance.outputSchema,
};

const _$PromptStageEnumMap = {
  PromptStage.admit: 'admit',
  PromptStage.route: 'route',
  PromptStage.precheck: 'precheck',
  PromptStage.hydrate: 'hydrate',
  PromptStage.assemble: 'assemble',
  PromptStage.act: 'act',
  PromptStage.compact: 'compact',
  PromptStage.settle: 'settle',
  PromptStage.deliver: 'deliver',
  PromptStage.learn: 'learn',
};

const _$PromptSlotGroupEnumMap = {
  PromptSlotGroup.soul: 'soul',
  PromptSlotGroup.runtimeContract: 'runtime_contract',
  PromptSlotGroup.temporal: 'temporal',
  PromptSlotGroup.skills: 'skills',
  PromptSlotGroup.memory: 'memory',
  PromptSlotGroup.context: 'context',
  PromptSlotGroup.router: 'router',
  PromptSlotGroup.preflight: 'preflight',
  PromptSlotGroup.computerUse: 'computer_use',
  PromptSlotGroup.approval: 'approval',
  PromptSlotGroup.routine: 'routine',
  PromptSlotGroup.envelope: 'envelope',
  PromptSlotGroup.compaction: 'compaction',
  PromptSlotGroup.learning: 'learning',
  PromptSlotGroup.subagent: 'subagent',
  PromptSlotGroup.repair: 'repair',
  PromptSlotGroup.teach: 'teach',
  PromptSlotGroup.selector: 'selector',
};

const _$PromptPlacementEnumMap = {
  PromptPlacement.systemStable: 'system_stable',
  PromptPlacement.systemVolatile: 'system_volatile',
  PromptPlacement.userPrefix: 'user_prefix',
  PromptPlacement.userSuffix: 'user_suffix',
  PromptPlacement.sideSystem: 'side_system',
  PromptPlacement.sideUser: 'side_user',
};

const _$PromptModelRoleEnumMap = {
  PromptModelRole.main: 'main',
  PromptModelRole.computer: 'computer',
  PromptModelRole.approval: 'approval',
  PromptModelRole.upkeep: 'upkeep',
  PromptModelRole.router: 'router',
  PromptModelRole.selector: 'selector',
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

// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'db.dart';

// ignore_for_file: type=lint
class $CachedBotsTable extends CachedBots
    with TableInfo<$CachedBotsTable, CachedBotRow> {
  @override
  final GeneratedDatabase attachedDatabase;
  final String? _alias;
  $CachedBotsTable(this.attachedDatabase, [this._alias]);
  static const VerificationMeta _idMeta = const VerificationMeta('id');
  @override
  late final GeneratedColumn<String> id = GeneratedColumn<String>(
    'id',
    aliasedName,
    false,
    type: DriftSqlType.string,
    requiredDuringInsert: true,
  );
  static const VerificationMeta _accountIdMeta = const VerificationMeta(
    'accountId',
  );
  @override
  late final GeneratedColumn<String> accountId = GeneratedColumn<String>(
    'account_id',
    aliasedName,
    false,
    type: DriftSqlType.string,
    requiredDuringInsert: false,
    defaultValue: const Constant(''),
  );
  static const VerificationMeta _nameMeta = const VerificationMeta('name');
  @override
  late final GeneratedColumn<String> name = GeneratedColumn<String>(
    'name',
    aliasedName,
    true,
    type: DriftSqlType.string,
    requiredDuringInsert: false,
  );
  static const VerificationMeta _avatarMeta = const VerificationMeta('avatar');
  @override
  late final GeneratedColumn<String> avatar = GeneratedColumn<String>(
    'avatar',
    aliasedName,
    true,
    type: DriftSqlType.string,
    requiredDuringInsert: false,
  );
  static const VerificationMeta _instructionsMeta = const VerificationMeta(
    'instructions',
  );
  @override
  late final GeneratedColumn<String> instructions = GeneratedColumn<String>(
    'instructions',
    aliasedName,
    true,
    type: DriftSqlType.string,
    requiredDuringInsert: false,
  );
  static const VerificationMeta _modelsJsonMeta = const VerificationMeta(
    'modelsJson',
  );
  @override
  late final GeneratedColumn<String> modelsJson = GeneratedColumn<String>(
    'models_json',
    aliasedName,
    true,
    type: DriftSqlType.string,
    requiredDuringInsert: false,
  );
  static const VerificationMeta _computerIdMeta = const VerificationMeta(
    'computerId',
  );
  @override
  late final GeneratedColumn<String> computerId = GeneratedColumn<String>(
    'computer_id',
    aliasedName,
    true,
    type: DriftSqlType.string,
    requiredDuringInsert: false,
  );
  static const VerificationMeta _placementMeta = const VerificationMeta(
    'placement',
  );
  @override
  late final GeneratedColumn<String> placement = GeneratedColumn<String>(
    'placement',
    aliasedName,
    true,
    type: DriftSqlType.string,
    requiredDuringInsert: false,
  );
  static const VerificationMeta _approvalModeMeta = const VerificationMeta(
    'approvalMode',
  );
  @override
  late final GeneratedColumn<String> approvalMode = GeneratedColumn<String>(
    'approval_mode',
    aliasedName,
    true,
    type: DriftSqlType.string,
    requiredDuringInsert: false,
  );
  static const VerificationMeta _memoryOnMeta = const VerificationMeta(
    'memoryOn',
  );
  @override
  late final GeneratedColumn<bool> memoryOn = GeneratedColumn<bool>(
    'memory_on',
    aliasedName,
    true,
    type: DriftSqlType.bool,
    requiredDuringInsert: false,
    defaultConstraints: GeneratedColumn.constraintIsAlways(
      'CHECK ("memory_on" IN (0, 1))',
    ),
  );
  static const VerificationMeta _versionMeta = const VerificationMeta(
    'version',
  );
  @override
  late final GeneratedColumn<int> version = GeneratedColumn<int>(
    'version',
    aliasedName,
    true,
    type: DriftSqlType.int,
    requiredDuringInsert: false,
  );
  static const VerificationMeta _onlineMeta = const VerificationMeta('online');
  @override
  late final GeneratedColumn<bool> online = GeneratedColumn<bool>(
    'online',
    aliasedName,
    false,
    type: DriftSqlType.bool,
    requiredDuringInsert: false,
    defaultConstraints: GeneratedColumn.constraintIsAlways(
      'CHECK ("online" IN (0, 1))',
    ),
    defaultValue: const Constant(false),
  );
  static const VerificationMeta _presenceStateMeta = const VerificationMeta(
    'presenceState',
  );
  @override
  late final GeneratedColumn<String> presenceState = GeneratedColumn<String>(
    'presence_state',
    aliasedName,
    true,
    type: DriftSqlType.string,
    requiredDuringInsert: false,
  );
  static const VerificationMeta _deletedAtMeta = const VerificationMeta(
    'deletedAt',
  );
  @override
  late final GeneratedColumn<DateTime> deletedAt = GeneratedColumn<DateTime>(
    'deleted_at',
    aliasedName,
    true,
    type: DriftSqlType.dateTime,
    requiredDuringInsert: false,
  );
  static const VerificationMeta _createdAtMeta = const VerificationMeta(
    'createdAt',
  );
  @override
  late final GeneratedColumn<DateTime> createdAt = GeneratedColumn<DateTime>(
    'created_at',
    aliasedName,
    true,
    type: DriftSqlType.dateTime,
    requiredDuringInsert: false,
  );
  static const VerificationMeta _cachedAtMeta = const VerificationMeta(
    'cachedAt',
  );
  @override
  late final GeneratedColumn<DateTime> cachedAt = GeneratedColumn<DateTime>(
    'cached_at',
    aliasedName,
    false,
    type: DriftSqlType.dateTime,
    requiredDuringInsert: true,
  );
  static const VerificationMeta _rawJsonMeta = const VerificationMeta(
    'rawJson',
  );
  @override
  late final GeneratedColumn<String> rawJson = GeneratedColumn<String>(
    'raw_json',
    aliasedName,
    false,
    type: DriftSqlType.string,
    requiredDuringInsert: true,
  );
  @override
  List<GeneratedColumn> get $columns => [
    id,
    accountId,
    name,
    avatar,
    instructions,
    modelsJson,
    computerId,
    placement,
    approvalMode,
    memoryOn,
    version,
    online,
    presenceState,
    deletedAt,
    createdAt,
    cachedAt,
    rawJson,
  ];
  @override
  String get aliasedName => _alias ?? actualTableName;
  @override
  String get actualTableName => $name;
  static const String $name = 'cached_bots';
  @override
  VerificationContext validateIntegrity(
    Insertable<CachedBotRow> instance, {
    bool isInserting = false,
  }) {
    final context = VerificationContext();
    final data = instance.toColumns(true);
    if (data.containsKey('id')) {
      context.handle(_idMeta, id.isAcceptableOrUnknown(data['id']!, _idMeta));
    } else if (isInserting) {
      context.missing(_idMeta);
    }
    if (data.containsKey('account_id')) {
      context.handle(
        _accountIdMeta,
        accountId.isAcceptableOrUnknown(data['account_id']!, _accountIdMeta),
      );
    }
    if (data.containsKey('name')) {
      context.handle(
        _nameMeta,
        name.isAcceptableOrUnknown(data['name']!, _nameMeta),
      );
    }
    if (data.containsKey('avatar')) {
      context.handle(
        _avatarMeta,
        avatar.isAcceptableOrUnknown(data['avatar']!, _avatarMeta),
      );
    }
    if (data.containsKey('instructions')) {
      context.handle(
        _instructionsMeta,
        instructions.isAcceptableOrUnknown(
          data['instructions']!,
          _instructionsMeta,
        ),
      );
    }
    if (data.containsKey('models_json')) {
      context.handle(
        _modelsJsonMeta,
        modelsJson.isAcceptableOrUnknown(data['models_json']!, _modelsJsonMeta),
      );
    }
    if (data.containsKey('computer_id')) {
      context.handle(
        _computerIdMeta,
        computerId.isAcceptableOrUnknown(data['computer_id']!, _computerIdMeta),
      );
    }
    if (data.containsKey('placement')) {
      context.handle(
        _placementMeta,
        placement.isAcceptableOrUnknown(data['placement']!, _placementMeta),
      );
    }
    if (data.containsKey('approval_mode')) {
      context.handle(
        _approvalModeMeta,
        approvalMode.isAcceptableOrUnknown(
          data['approval_mode']!,
          _approvalModeMeta,
        ),
      );
    }
    if (data.containsKey('memory_on')) {
      context.handle(
        _memoryOnMeta,
        memoryOn.isAcceptableOrUnknown(data['memory_on']!, _memoryOnMeta),
      );
    }
    if (data.containsKey('version')) {
      context.handle(
        _versionMeta,
        version.isAcceptableOrUnknown(data['version']!, _versionMeta),
      );
    }
    if (data.containsKey('online')) {
      context.handle(
        _onlineMeta,
        online.isAcceptableOrUnknown(data['online']!, _onlineMeta),
      );
    }
    if (data.containsKey('presence_state')) {
      context.handle(
        _presenceStateMeta,
        presenceState.isAcceptableOrUnknown(
          data['presence_state']!,
          _presenceStateMeta,
        ),
      );
    }
    if (data.containsKey('deleted_at')) {
      context.handle(
        _deletedAtMeta,
        deletedAt.isAcceptableOrUnknown(data['deleted_at']!, _deletedAtMeta),
      );
    }
    if (data.containsKey('created_at')) {
      context.handle(
        _createdAtMeta,
        createdAt.isAcceptableOrUnknown(data['created_at']!, _createdAtMeta),
      );
    }
    if (data.containsKey('cached_at')) {
      context.handle(
        _cachedAtMeta,
        cachedAt.isAcceptableOrUnknown(data['cached_at']!, _cachedAtMeta),
      );
    } else if (isInserting) {
      context.missing(_cachedAtMeta);
    }
    if (data.containsKey('raw_json')) {
      context.handle(
        _rawJsonMeta,
        rawJson.isAcceptableOrUnknown(data['raw_json']!, _rawJsonMeta),
      );
    } else if (isInserting) {
      context.missing(_rawJsonMeta);
    }
    return context;
  }

  @override
  Set<GeneratedColumn> get $primaryKey => {accountId, id};
  @override
  CachedBotRow map(Map<String, dynamic> data, {String? tablePrefix}) {
    final effectivePrefix = tablePrefix != null ? '$tablePrefix.' : '';
    return CachedBotRow(
      id: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}id'],
      )!,
      accountId: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}account_id'],
      )!,
      name: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}name'],
      ),
      avatar: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}avatar'],
      ),
      instructions: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}instructions'],
      ),
      modelsJson: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}models_json'],
      ),
      computerId: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}computer_id'],
      ),
      placement: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}placement'],
      ),
      approvalMode: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}approval_mode'],
      ),
      memoryOn: attachedDatabase.typeMapping.read(
        DriftSqlType.bool,
        data['${effectivePrefix}memory_on'],
      ),
      version: attachedDatabase.typeMapping.read(
        DriftSqlType.int,
        data['${effectivePrefix}version'],
      ),
      online: attachedDatabase.typeMapping.read(
        DriftSqlType.bool,
        data['${effectivePrefix}online'],
      )!,
      presenceState: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}presence_state'],
      ),
      deletedAt: attachedDatabase.typeMapping.read(
        DriftSqlType.dateTime,
        data['${effectivePrefix}deleted_at'],
      ),
      createdAt: attachedDatabase.typeMapping.read(
        DriftSqlType.dateTime,
        data['${effectivePrefix}created_at'],
      ),
      cachedAt: attachedDatabase.typeMapping.read(
        DriftSqlType.dateTime,
        data['${effectivePrefix}cached_at'],
      )!,
      rawJson: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}raw_json'],
      )!,
    );
  }

  @override
  $CachedBotsTable createAlias(String alias) {
    return $CachedBotsTable(attachedDatabase, alias);
  }
}

class CachedBotRow extends DataClass implements Insertable<CachedBotRow> {
  final String id;
  final String accountId;
  final String? name;
  final String? avatar;
  final String? instructions;
  final String? modelsJson;
  final String? computerId;
  final String? placement;
  final String? approvalMode;
  final bool? memoryOn;
  final int? version;
  final bool online;
  final String? presenceState;
  final DateTime? deletedAt;
  final DateTime? createdAt;
  final DateTime cachedAt;
  final String rawJson;
  const CachedBotRow({
    required this.id,
    required this.accountId,
    this.name,
    this.avatar,
    this.instructions,
    this.modelsJson,
    this.computerId,
    this.placement,
    this.approvalMode,
    this.memoryOn,
    this.version,
    required this.online,
    this.presenceState,
    this.deletedAt,
    this.createdAt,
    required this.cachedAt,
    required this.rawJson,
  });
  @override
  Map<String, Expression> toColumns(bool nullToAbsent) {
    final map = <String, Expression>{};
    map['id'] = Variable<String>(id);
    map['account_id'] = Variable<String>(accountId);
    if (!nullToAbsent || name != null) {
      map['name'] = Variable<String>(name);
    }
    if (!nullToAbsent || avatar != null) {
      map['avatar'] = Variable<String>(avatar);
    }
    if (!nullToAbsent || instructions != null) {
      map['instructions'] = Variable<String>(instructions);
    }
    if (!nullToAbsent || modelsJson != null) {
      map['models_json'] = Variable<String>(modelsJson);
    }
    if (!nullToAbsent || computerId != null) {
      map['computer_id'] = Variable<String>(computerId);
    }
    if (!nullToAbsent || placement != null) {
      map['placement'] = Variable<String>(placement);
    }
    if (!nullToAbsent || approvalMode != null) {
      map['approval_mode'] = Variable<String>(approvalMode);
    }
    if (!nullToAbsent || memoryOn != null) {
      map['memory_on'] = Variable<bool>(memoryOn);
    }
    if (!nullToAbsent || version != null) {
      map['version'] = Variable<int>(version);
    }
    map['online'] = Variable<bool>(online);
    if (!nullToAbsent || presenceState != null) {
      map['presence_state'] = Variable<String>(presenceState);
    }
    if (!nullToAbsent || deletedAt != null) {
      map['deleted_at'] = Variable<DateTime>(deletedAt);
    }
    if (!nullToAbsent || createdAt != null) {
      map['created_at'] = Variable<DateTime>(createdAt);
    }
    map['cached_at'] = Variable<DateTime>(cachedAt);
    map['raw_json'] = Variable<String>(rawJson);
    return map;
  }

  CachedBotsCompanion toCompanion(bool nullToAbsent) {
    return CachedBotsCompanion(
      id: Value(id),
      accountId: Value(accountId),
      name: name == null && nullToAbsent ? const Value.absent() : Value(name),
      avatar: avatar == null && nullToAbsent
          ? const Value.absent()
          : Value(avatar),
      instructions: instructions == null && nullToAbsent
          ? const Value.absent()
          : Value(instructions),
      modelsJson: modelsJson == null && nullToAbsent
          ? const Value.absent()
          : Value(modelsJson),
      computerId: computerId == null && nullToAbsent
          ? const Value.absent()
          : Value(computerId),
      placement: placement == null && nullToAbsent
          ? const Value.absent()
          : Value(placement),
      approvalMode: approvalMode == null && nullToAbsent
          ? const Value.absent()
          : Value(approvalMode),
      memoryOn: memoryOn == null && nullToAbsent
          ? const Value.absent()
          : Value(memoryOn),
      version: version == null && nullToAbsent
          ? const Value.absent()
          : Value(version),
      online: Value(online),
      presenceState: presenceState == null && nullToAbsent
          ? const Value.absent()
          : Value(presenceState),
      deletedAt: deletedAt == null && nullToAbsent
          ? const Value.absent()
          : Value(deletedAt),
      createdAt: createdAt == null && nullToAbsent
          ? const Value.absent()
          : Value(createdAt),
      cachedAt: Value(cachedAt),
      rawJson: Value(rawJson),
    );
  }

  factory CachedBotRow.fromJson(
    Map<String, dynamic> json, {
    ValueSerializer? serializer,
  }) {
    serializer ??= driftRuntimeOptions.defaultSerializer;
    return CachedBotRow(
      id: serializer.fromJson<String>(json['id']),
      accountId: serializer.fromJson<String>(json['accountId']),
      name: serializer.fromJson<String?>(json['name']),
      avatar: serializer.fromJson<String?>(json['avatar']),
      instructions: serializer.fromJson<String?>(json['instructions']),
      modelsJson: serializer.fromJson<String?>(json['modelsJson']),
      computerId: serializer.fromJson<String?>(json['computerId']),
      placement: serializer.fromJson<String?>(json['placement']),
      approvalMode: serializer.fromJson<String?>(json['approvalMode']),
      memoryOn: serializer.fromJson<bool?>(json['memoryOn']),
      version: serializer.fromJson<int?>(json['version']),
      online: serializer.fromJson<bool>(json['online']),
      presenceState: serializer.fromJson<String?>(json['presenceState']),
      deletedAt: serializer.fromJson<DateTime?>(json['deletedAt']),
      createdAt: serializer.fromJson<DateTime?>(json['createdAt']),
      cachedAt: serializer.fromJson<DateTime>(json['cachedAt']),
      rawJson: serializer.fromJson<String>(json['rawJson']),
    );
  }
  @override
  Map<String, dynamic> toJson({ValueSerializer? serializer}) {
    serializer ??= driftRuntimeOptions.defaultSerializer;
    return <String, dynamic>{
      'id': serializer.toJson<String>(id),
      'accountId': serializer.toJson<String>(accountId),
      'name': serializer.toJson<String?>(name),
      'avatar': serializer.toJson<String?>(avatar),
      'instructions': serializer.toJson<String?>(instructions),
      'modelsJson': serializer.toJson<String?>(modelsJson),
      'computerId': serializer.toJson<String?>(computerId),
      'placement': serializer.toJson<String?>(placement),
      'approvalMode': serializer.toJson<String?>(approvalMode),
      'memoryOn': serializer.toJson<bool?>(memoryOn),
      'version': serializer.toJson<int?>(version),
      'online': serializer.toJson<bool>(online),
      'presenceState': serializer.toJson<String?>(presenceState),
      'deletedAt': serializer.toJson<DateTime?>(deletedAt),
      'createdAt': serializer.toJson<DateTime?>(createdAt),
      'cachedAt': serializer.toJson<DateTime>(cachedAt),
      'rawJson': serializer.toJson<String>(rawJson),
    };
  }

  CachedBotRow copyWith({
    String? id,
    String? accountId,
    Value<String?> name = const Value.absent(),
    Value<String?> avatar = const Value.absent(),
    Value<String?> instructions = const Value.absent(),
    Value<String?> modelsJson = const Value.absent(),
    Value<String?> computerId = const Value.absent(),
    Value<String?> placement = const Value.absent(),
    Value<String?> approvalMode = const Value.absent(),
    Value<bool?> memoryOn = const Value.absent(),
    Value<int?> version = const Value.absent(),
    bool? online,
    Value<String?> presenceState = const Value.absent(),
    Value<DateTime?> deletedAt = const Value.absent(),
    Value<DateTime?> createdAt = const Value.absent(),
    DateTime? cachedAt,
    String? rawJson,
  }) => CachedBotRow(
    id: id ?? this.id,
    accountId: accountId ?? this.accountId,
    name: name.present ? name.value : this.name,
    avatar: avatar.present ? avatar.value : this.avatar,
    instructions: instructions.present ? instructions.value : this.instructions,
    modelsJson: modelsJson.present ? modelsJson.value : this.modelsJson,
    computerId: computerId.present ? computerId.value : this.computerId,
    placement: placement.present ? placement.value : this.placement,
    approvalMode: approvalMode.present ? approvalMode.value : this.approvalMode,
    memoryOn: memoryOn.present ? memoryOn.value : this.memoryOn,
    version: version.present ? version.value : this.version,
    online: online ?? this.online,
    presenceState: presenceState.present
        ? presenceState.value
        : this.presenceState,
    deletedAt: deletedAt.present ? deletedAt.value : this.deletedAt,
    createdAt: createdAt.present ? createdAt.value : this.createdAt,
    cachedAt: cachedAt ?? this.cachedAt,
    rawJson: rawJson ?? this.rawJson,
  );
  CachedBotRow copyWithCompanion(CachedBotsCompanion data) {
    return CachedBotRow(
      id: data.id.present ? data.id.value : this.id,
      accountId: data.accountId.present ? data.accountId.value : this.accountId,
      name: data.name.present ? data.name.value : this.name,
      avatar: data.avatar.present ? data.avatar.value : this.avatar,
      instructions: data.instructions.present
          ? data.instructions.value
          : this.instructions,
      modelsJson: data.modelsJson.present
          ? data.modelsJson.value
          : this.modelsJson,
      computerId: data.computerId.present
          ? data.computerId.value
          : this.computerId,
      placement: data.placement.present ? data.placement.value : this.placement,
      approvalMode: data.approvalMode.present
          ? data.approvalMode.value
          : this.approvalMode,
      memoryOn: data.memoryOn.present ? data.memoryOn.value : this.memoryOn,
      version: data.version.present ? data.version.value : this.version,
      online: data.online.present ? data.online.value : this.online,
      presenceState: data.presenceState.present
          ? data.presenceState.value
          : this.presenceState,
      deletedAt: data.deletedAt.present ? data.deletedAt.value : this.deletedAt,
      createdAt: data.createdAt.present ? data.createdAt.value : this.createdAt,
      cachedAt: data.cachedAt.present ? data.cachedAt.value : this.cachedAt,
      rawJson: data.rawJson.present ? data.rawJson.value : this.rawJson,
    );
  }

  @override
  String toString() {
    return (StringBuffer('CachedBotRow(')
          ..write('id: $id, ')
          ..write('accountId: $accountId, ')
          ..write('name: $name, ')
          ..write('avatar: $avatar, ')
          ..write('instructions: $instructions, ')
          ..write('modelsJson: $modelsJson, ')
          ..write('computerId: $computerId, ')
          ..write('placement: $placement, ')
          ..write('approvalMode: $approvalMode, ')
          ..write('memoryOn: $memoryOn, ')
          ..write('version: $version, ')
          ..write('online: $online, ')
          ..write('presenceState: $presenceState, ')
          ..write('deletedAt: $deletedAt, ')
          ..write('createdAt: $createdAt, ')
          ..write('cachedAt: $cachedAt, ')
          ..write('rawJson: $rawJson')
          ..write(')'))
        .toString();
  }

  @override
  int get hashCode => Object.hash(
    id,
    accountId,
    name,
    avatar,
    instructions,
    modelsJson,
    computerId,
    placement,
    approvalMode,
    memoryOn,
    version,
    online,
    presenceState,
    deletedAt,
    createdAt,
    cachedAt,
    rawJson,
  );
  @override
  bool operator ==(Object other) =>
      identical(this, other) ||
      (other is CachedBotRow &&
          other.id == this.id &&
          other.accountId == this.accountId &&
          other.name == this.name &&
          other.avatar == this.avatar &&
          other.instructions == this.instructions &&
          other.modelsJson == this.modelsJson &&
          other.computerId == this.computerId &&
          other.placement == this.placement &&
          other.approvalMode == this.approvalMode &&
          other.memoryOn == this.memoryOn &&
          other.version == this.version &&
          other.online == this.online &&
          other.presenceState == this.presenceState &&
          other.deletedAt == this.deletedAt &&
          other.createdAt == this.createdAt &&
          other.cachedAt == this.cachedAt &&
          other.rawJson == this.rawJson);
}

class CachedBotsCompanion extends UpdateCompanion<CachedBotRow> {
  final Value<String> id;
  final Value<String> accountId;
  final Value<String?> name;
  final Value<String?> avatar;
  final Value<String?> instructions;
  final Value<String?> modelsJson;
  final Value<String?> computerId;
  final Value<String?> placement;
  final Value<String?> approvalMode;
  final Value<bool?> memoryOn;
  final Value<int?> version;
  final Value<bool> online;
  final Value<String?> presenceState;
  final Value<DateTime?> deletedAt;
  final Value<DateTime?> createdAt;
  final Value<DateTime> cachedAt;
  final Value<String> rawJson;
  final Value<int> rowid;
  const CachedBotsCompanion({
    this.id = const Value.absent(),
    this.accountId = const Value.absent(),
    this.name = const Value.absent(),
    this.avatar = const Value.absent(),
    this.instructions = const Value.absent(),
    this.modelsJson = const Value.absent(),
    this.computerId = const Value.absent(),
    this.placement = const Value.absent(),
    this.approvalMode = const Value.absent(),
    this.memoryOn = const Value.absent(),
    this.version = const Value.absent(),
    this.online = const Value.absent(),
    this.presenceState = const Value.absent(),
    this.deletedAt = const Value.absent(),
    this.createdAt = const Value.absent(),
    this.cachedAt = const Value.absent(),
    this.rawJson = const Value.absent(),
    this.rowid = const Value.absent(),
  });
  CachedBotsCompanion.insert({
    required String id,
    this.accountId = const Value.absent(),
    this.name = const Value.absent(),
    this.avatar = const Value.absent(),
    this.instructions = const Value.absent(),
    this.modelsJson = const Value.absent(),
    this.computerId = const Value.absent(),
    this.placement = const Value.absent(),
    this.approvalMode = const Value.absent(),
    this.memoryOn = const Value.absent(),
    this.version = const Value.absent(),
    this.online = const Value.absent(),
    this.presenceState = const Value.absent(),
    this.deletedAt = const Value.absent(),
    this.createdAt = const Value.absent(),
    required DateTime cachedAt,
    required String rawJson,
    this.rowid = const Value.absent(),
  }) : id = Value(id),
       cachedAt = Value(cachedAt),
       rawJson = Value(rawJson);
  static Insertable<CachedBotRow> custom({
    Expression<String>? id,
    Expression<String>? accountId,
    Expression<String>? name,
    Expression<String>? avatar,
    Expression<String>? instructions,
    Expression<String>? modelsJson,
    Expression<String>? computerId,
    Expression<String>? placement,
    Expression<String>? approvalMode,
    Expression<bool>? memoryOn,
    Expression<int>? version,
    Expression<bool>? online,
    Expression<String>? presenceState,
    Expression<DateTime>? deletedAt,
    Expression<DateTime>? createdAt,
    Expression<DateTime>? cachedAt,
    Expression<String>? rawJson,
    Expression<int>? rowid,
  }) {
    return RawValuesInsertable({
      if (id != null) 'id': id,
      if (accountId != null) 'account_id': accountId,
      if (name != null) 'name': name,
      if (avatar != null) 'avatar': avatar,
      if (instructions != null) 'instructions': instructions,
      if (modelsJson != null) 'models_json': modelsJson,
      if (computerId != null) 'computer_id': computerId,
      if (placement != null) 'placement': placement,
      if (approvalMode != null) 'approval_mode': approvalMode,
      if (memoryOn != null) 'memory_on': memoryOn,
      if (version != null) 'version': version,
      if (online != null) 'online': online,
      if (presenceState != null) 'presence_state': presenceState,
      if (deletedAt != null) 'deleted_at': deletedAt,
      if (createdAt != null) 'created_at': createdAt,
      if (cachedAt != null) 'cached_at': cachedAt,
      if (rawJson != null) 'raw_json': rawJson,
      if (rowid != null) 'rowid': rowid,
    });
  }

  CachedBotsCompanion copyWith({
    Value<String>? id,
    Value<String>? accountId,
    Value<String?>? name,
    Value<String?>? avatar,
    Value<String?>? instructions,
    Value<String?>? modelsJson,
    Value<String?>? computerId,
    Value<String?>? placement,
    Value<String?>? approvalMode,
    Value<bool?>? memoryOn,
    Value<int?>? version,
    Value<bool>? online,
    Value<String?>? presenceState,
    Value<DateTime?>? deletedAt,
    Value<DateTime?>? createdAt,
    Value<DateTime>? cachedAt,
    Value<String>? rawJson,
    Value<int>? rowid,
  }) {
    return CachedBotsCompanion(
      id: id ?? this.id,
      accountId: accountId ?? this.accountId,
      name: name ?? this.name,
      avatar: avatar ?? this.avatar,
      instructions: instructions ?? this.instructions,
      modelsJson: modelsJson ?? this.modelsJson,
      computerId: computerId ?? this.computerId,
      placement: placement ?? this.placement,
      approvalMode: approvalMode ?? this.approvalMode,
      memoryOn: memoryOn ?? this.memoryOn,
      version: version ?? this.version,
      online: online ?? this.online,
      presenceState: presenceState ?? this.presenceState,
      deletedAt: deletedAt ?? this.deletedAt,
      createdAt: createdAt ?? this.createdAt,
      cachedAt: cachedAt ?? this.cachedAt,
      rawJson: rawJson ?? this.rawJson,
      rowid: rowid ?? this.rowid,
    );
  }

  @override
  Map<String, Expression> toColumns(bool nullToAbsent) {
    final map = <String, Expression>{};
    if (id.present) {
      map['id'] = Variable<String>(id.value);
    }
    if (accountId.present) {
      map['account_id'] = Variable<String>(accountId.value);
    }
    if (name.present) {
      map['name'] = Variable<String>(name.value);
    }
    if (avatar.present) {
      map['avatar'] = Variable<String>(avatar.value);
    }
    if (instructions.present) {
      map['instructions'] = Variable<String>(instructions.value);
    }
    if (modelsJson.present) {
      map['models_json'] = Variable<String>(modelsJson.value);
    }
    if (computerId.present) {
      map['computer_id'] = Variable<String>(computerId.value);
    }
    if (placement.present) {
      map['placement'] = Variable<String>(placement.value);
    }
    if (approvalMode.present) {
      map['approval_mode'] = Variable<String>(approvalMode.value);
    }
    if (memoryOn.present) {
      map['memory_on'] = Variable<bool>(memoryOn.value);
    }
    if (version.present) {
      map['version'] = Variable<int>(version.value);
    }
    if (online.present) {
      map['online'] = Variable<bool>(online.value);
    }
    if (presenceState.present) {
      map['presence_state'] = Variable<String>(presenceState.value);
    }
    if (deletedAt.present) {
      map['deleted_at'] = Variable<DateTime>(deletedAt.value);
    }
    if (createdAt.present) {
      map['created_at'] = Variable<DateTime>(createdAt.value);
    }
    if (cachedAt.present) {
      map['cached_at'] = Variable<DateTime>(cachedAt.value);
    }
    if (rawJson.present) {
      map['raw_json'] = Variable<String>(rawJson.value);
    }
    if (rowid.present) {
      map['rowid'] = Variable<int>(rowid.value);
    }
    return map;
  }

  @override
  String toString() {
    return (StringBuffer('CachedBotsCompanion(')
          ..write('id: $id, ')
          ..write('accountId: $accountId, ')
          ..write('name: $name, ')
          ..write('avatar: $avatar, ')
          ..write('instructions: $instructions, ')
          ..write('modelsJson: $modelsJson, ')
          ..write('computerId: $computerId, ')
          ..write('placement: $placement, ')
          ..write('approvalMode: $approvalMode, ')
          ..write('memoryOn: $memoryOn, ')
          ..write('version: $version, ')
          ..write('online: $online, ')
          ..write('presenceState: $presenceState, ')
          ..write('deletedAt: $deletedAt, ')
          ..write('createdAt: $createdAt, ')
          ..write('cachedAt: $cachedAt, ')
          ..write('rawJson: $rawJson, ')
          ..write('rowid: $rowid')
          ..write(')'))
        .toString();
  }
}

class $CachedConversationsTable extends CachedConversations
    with TableInfo<$CachedConversationsTable, CachedConversationRow> {
  @override
  final GeneratedDatabase attachedDatabase;
  final String? _alias;
  $CachedConversationsTable(this.attachedDatabase, [this._alias]);
  static const VerificationMeta _idMeta = const VerificationMeta('id');
  @override
  late final GeneratedColumn<String> id = GeneratedColumn<String>(
    'id',
    aliasedName,
    false,
    type: DriftSqlType.string,
    requiredDuringInsert: true,
  );
  static const VerificationMeta _accountIdMeta = const VerificationMeta(
    'accountId',
  );
  @override
  late final GeneratedColumn<String> accountId = GeneratedColumn<String>(
    'account_id',
    aliasedName,
    false,
    type: DriftSqlType.string,
    requiredDuringInsert: false,
    defaultValue: const Constant(''),
  );
  static const VerificationMeta _botIdMeta = const VerificationMeta('botId');
  @override
  late final GeneratedColumn<String> botId = GeneratedColumn<String>(
    'bot_id',
    aliasedName,
    true,
    type: DriftSqlType.string,
    requiredDuringInsert: false,
  );
  static const VerificationMeta _channelIdMeta = const VerificationMeta(
    'channelId',
  );
  @override
  late final GeneratedColumn<String> channelId = GeneratedColumn<String>(
    'channel_id',
    aliasedName,
    true,
    type: DriftSqlType.string,
    requiredDuringInsert: false,
  );
  static const VerificationMeta _kindMeta = const VerificationMeta('kind');
  @override
  late final GeneratedColumn<String> kind = GeneratedColumn<String>(
    'kind',
    aliasedName,
    true,
    type: DriftSqlType.string,
    requiredDuringInsert: false,
  );
  static const VerificationMeta _titleMeta = const VerificationMeta('title');
  @override
  late final GeneratedColumn<String> title = GeneratedColumn<String>(
    'title',
    aliasedName,
    true,
    type: DriftSqlType.string,
    requiredDuringInsert: false,
  );
  static const VerificationMeta _parentIdMeta = const VerificationMeta(
    'parentId',
  );
  @override
  late final GeneratedColumn<String> parentId = GeneratedColumn<String>(
    'parent_id',
    aliasedName,
    true,
    type: DriftSqlType.string,
    requiredDuringInsert: false,
  );
  static const VerificationMeta _createdAtMeta = const VerificationMeta(
    'createdAt',
  );
  @override
  late final GeneratedColumn<DateTime> createdAt = GeneratedColumn<DateTime>(
    'created_at',
    aliasedName,
    true,
    type: DriftSqlType.dateTime,
    requiredDuringInsert: false,
  );
  static const VerificationMeta _lastActivityAtMeta = const VerificationMeta(
    'lastActivityAt',
  );
  @override
  late final GeneratedColumn<DateTime> lastActivityAt =
      GeneratedColumn<DateTime>(
        'last_activity_at',
        aliasedName,
        true,
        type: DriftSqlType.dateTime,
        requiredDuringInsert: false,
      );
  static const VerificationMeta _cachedAtMeta = const VerificationMeta(
    'cachedAt',
  );
  @override
  late final GeneratedColumn<DateTime> cachedAt = GeneratedColumn<DateTime>(
    'cached_at',
    aliasedName,
    false,
    type: DriftSqlType.dateTime,
    requiredDuringInsert: true,
  );
  static const VerificationMeta _rawJsonMeta = const VerificationMeta(
    'rawJson',
  );
  @override
  late final GeneratedColumn<String> rawJson = GeneratedColumn<String>(
    'raw_json',
    aliasedName,
    false,
    type: DriftSqlType.string,
    requiredDuringInsert: true,
  );
  @override
  List<GeneratedColumn> get $columns => [
    id,
    accountId,
    botId,
    channelId,
    kind,
    title,
    parentId,
    createdAt,
    lastActivityAt,
    cachedAt,
    rawJson,
  ];
  @override
  String get aliasedName => _alias ?? actualTableName;
  @override
  String get actualTableName => $name;
  static const String $name = 'cached_conversations';
  @override
  VerificationContext validateIntegrity(
    Insertable<CachedConversationRow> instance, {
    bool isInserting = false,
  }) {
    final context = VerificationContext();
    final data = instance.toColumns(true);
    if (data.containsKey('id')) {
      context.handle(_idMeta, id.isAcceptableOrUnknown(data['id']!, _idMeta));
    } else if (isInserting) {
      context.missing(_idMeta);
    }
    if (data.containsKey('account_id')) {
      context.handle(
        _accountIdMeta,
        accountId.isAcceptableOrUnknown(data['account_id']!, _accountIdMeta),
      );
    }
    if (data.containsKey('bot_id')) {
      context.handle(
        _botIdMeta,
        botId.isAcceptableOrUnknown(data['bot_id']!, _botIdMeta),
      );
    }
    if (data.containsKey('channel_id')) {
      context.handle(
        _channelIdMeta,
        channelId.isAcceptableOrUnknown(data['channel_id']!, _channelIdMeta),
      );
    }
    if (data.containsKey('kind')) {
      context.handle(
        _kindMeta,
        kind.isAcceptableOrUnknown(data['kind']!, _kindMeta),
      );
    }
    if (data.containsKey('title')) {
      context.handle(
        _titleMeta,
        title.isAcceptableOrUnknown(data['title']!, _titleMeta),
      );
    }
    if (data.containsKey('parent_id')) {
      context.handle(
        _parentIdMeta,
        parentId.isAcceptableOrUnknown(data['parent_id']!, _parentIdMeta),
      );
    }
    if (data.containsKey('created_at')) {
      context.handle(
        _createdAtMeta,
        createdAt.isAcceptableOrUnknown(data['created_at']!, _createdAtMeta),
      );
    }
    if (data.containsKey('last_activity_at')) {
      context.handle(
        _lastActivityAtMeta,
        lastActivityAt.isAcceptableOrUnknown(
          data['last_activity_at']!,
          _lastActivityAtMeta,
        ),
      );
    }
    if (data.containsKey('cached_at')) {
      context.handle(
        _cachedAtMeta,
        cachedAt.isAcceptableOrUnknown(data['cached_at']!, _cachedAtMeta),
      );
    } else if (isInserting) {
      context.missing(_cachedAtMeta);
    }
    if (data.containsKey('raw_json')) {
      context.handle(
        _rawJsonMeta,
        rawJson.isAcceptableOrUnknown(data['raw_json']!, _rawJsonMeta),
      );
    } else if (isInserting) {
      context.missing(_rawJsonMeta);
    }
    return context;
  }

  @override
  Set<GeneratedColumn> get $primaryKey => {accountId, id};
  @override
  CachedConversationRow map(Map<String, dynamic> data, {String? tablePrefix}) {
    final effectivePrefix = tablePrefix != null ? '$tablePrefix.' : '';
    return CachedConversationRow(
      id: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}id'],
      )!,
      accountId: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}account_id'],
      )!,
      botId: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}bot_id'],
      ),
      channelId: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}channel_id'],
      ),
      kind: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}kind'],
      ),
      title: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}title'],
      ),
      parentId: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}parent_id'],
      ),
      createdAt: attachedDatabase.typeMapping.read(
        DriftSqlType.dateTime,
        data['${effectivePrefix}created_at'],
      ),
      lastActivityAt: attachedDatabase.typeMapping.read(
        DriftSqlType.dateTime,
        data['${effectivePrefix}last_activity_at'],
      ),
      cachedAt: attachedDatabase.typeMapping.read(
        DriftSqlType.dateTime,
        data['${effectivePrefix}cached_at'],
      )!,
      rawJson: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}raw_json'],
      )!,
    );
  }

  @override
  $CachedConversationsTable createAlias(String alias) {
    return $CachedConversationsTable(attachedDatabase, alias);
  }
}

class CachedConversationRow extends DataClass
    implements Insertable<CachedConversationRow> {
  final String id;
  final String accountId;
  final String? botId;
  final String? channelId;
  final String? kind;
  final String? title;
  final String? parentId;
  final DateTime? createdAt;
  final DateTime? lastActivityAt;
  final DateTime cachedAt;
  final String rawJson;
  const CachedConversationRow({
    required this.id,
    required this.accountId,
    this.botId,
    this.channelId,
    this.kind,
    this.title,
    this.parentId,
    this.createdAt,
    this.lastActivityAt,
    required this.cachedAt,
    required this.rawJson,
  });
  @override
  Map<String, Expression> toColumns(bool nullToAbsent) {
    final map = <String, Expression>{};
    map['id'] = Variable<String>(id);
    map['account_id'] = Variable<String>(accountId);
    if (!nullToAbsent || botId != null) {
      map['bot_id'] = Variable<String>(botId);
    }
    if (!nullToAbsent || channelId != null) {
      map['channel_id'] = Variable<String>(channelId);
    }
    if (!nullToAbsent || kind != null) {
      map['kind'] = Variable<String>(kind);
    }
    if (!nullToAbsent || title != null) {
      map['title'] = Variable<String>(title);
    }
    if (!nullToAbsent || parentId != null) {
      map['parent_id'] = Variable<String>(parentId);
    }
    if (!nullToAbsent || createdAt != null) {
      map['created_at'] = Variable<DateTime>(createdAt);
    }
    if (!nullToAbsent || lastActivityAt != null) {
      map['last_activity_at'] = Variable<DateTime>(lastActivityAt);
    }
    map['cached_at'] = Variable<DateTime>(cachedAt);
    map['raw_json'] = Variable<String>(rawJson);
    return map;
  }

  CachedConversationsCompanion toCompanion(bool nullToAbsent) {
    return CachedConversationsCompanion(
      id: Value(id),
      accountId: Value(accountId),
      botId: botId == null && nullToAbsent
          ? const Value.absent()
          : Value(botId),
      channelId: channelId == null && nullToAbsent
          ? const Value.absent()
          : Value(channelId),
      kind: kind == null && nullToAbsent ? const Value.absent() : Value(kind),
      title: title == null && nullToAbsent
          ? const Value.absent()
          : Value(title),
      parentId: parentId == null && nullToAbsent
          ? const Value.absent()
          : Value(parentId),
      createdAt: createdAt == null && nullToAbsent
          ? const Value.absent()
          : Value(createdAt),
      lastActivityAt: lastActivityAt == null && nullToAbsent
          ? const Value.absent()
          : Value(lastActivityAt),
      cachedAt: Value(cachedAt),
      rawJson: Value(rawJson),
    );
  }

  factory CachedConversationRow.fromJson(
    Map<String, dynamic> json, {
    ValueSerializer? serializer,
  }) {
    serializer ??= driftRuntimeOptions.defaultSerializer;
    return CachedConversationRow(
      id: serializer.fromJson<String>(json['id']),
      accountId: serializer.fromJson<String>(json['accountId']),
      botId: serializer.fromJson<String?>(json['botId']),
      channelId: serializer.fromJson<String?>(json['channelId']),
      kind: serializer.fromJson<String?>(json['kind']),
      title: serializer.fromJson<String?>(json['title']),
      parentId: serializer.fromJson<String?>(json['parentId']),
      createdAt: serializer.fromJson<DateTime?>(json['createdAt']),
      lastActivityAt: serializer.fromJson<DateTime?>(json['lastActivityAt']),
      cachedAt: serializer.fromJson<DateTime>(json['cachedAt']),
      rawJson: serializer.fromJson<String>(json['rawJson']),
    );
  }
  @override
  Map<String, dynamic> toJson({ValueSerializer? serializer}) {
    serializer ??= driftRuntimeOptions.defaultSerializer;
    return <String, dynamic>{
      'id': serializer.toJson<String>(id),
      'accountId': serializer.toJson<String>(accountId),
      'botId': serializer.toJson<String?>(botId),
      'channelId': serializer.toJson<String?>(channelId),
      'kind': serializer.toJson<String?>(kind),
      'title': serializer.toJson<String?>(title),
      'parentId': serializer.toJson<String?>(parentId),
      'createdAt': serializer.toJson<DateTime?>(createdAt),
      'lastActivityAt': serializer.toJson<DateTime?>(lastActivityAt),
      'cachedAt': serializer.toJson<DateTime>(cachedAt),
      'rawJson': serializer.toJson<String>(rawJson),
    };
  }

  CachedConversationRow copyWith({
    String? id,
    String? accountId,
    Value<String?> botId = const Value.absent(),
    Value<String?> channelId = const Value.absent(),
    Value<String?> kind = const Value.absent(),
    Value<String?> title = const Value.absent(),
    Value<String?> parentId = const Value.absent(),
    Value<DateTime?> createdAt = const Value.absent(),
    Value<DateTime?> lastActivityAt = const Value.absent(),
    DateTime? cachedAt,
    String? rawJson,
  }) => CachedConversationRow(
    id: id ?? this.id,
    accountId: accountId ?? this.accountId,
    botId: botId.present ? botId.value : this.botId,
    channelId: channelId.present ? channelId.value : this.channelId,
    kind: kind.present ? kind.value : this.kind,
    title: title.present ? title.value : this.title,
    parentId: parentId.present ? parentId.value : this.parentId,
    createdAt: createdAt.present ? createdAt.value : this.createdAt,
    lastActivityAt: lastActivityAt.present
        ? lastActivityAt.value
        : this.lastActivityAt,
    cachedAt: cachedAt ?? this.cachedAt,
    rawJson: rawJson ?? this.rawJson,
  );
  CachedConversationRow copyWithCompanion(CachedConversationsCompanion data) {
    return CachedConversationRow(
      id: data.id.present ? data.id.value : this.id,
      accountId: data.accountId.present ? data.accountId.value : this.accountId,
      botId: data.botId.present ? data.botId.value : this.botId,
      channelId: data.channelId.present ? data.channelId.value : this.channelId,
      kind: data.kind.present ? data.kind.value : this.kind,
      title: data.title.present ? data.title.value : this.title,
      parentId: data.parentId.present ? data.parentId.value : this.parentId,
      createdAt: data.createdAt.present ? data.createdAt.value : this.createdAt,
      lastActivityAt: data.lastActivityAt.present
          ? data.lastActivityAt.value
          : this.lastActivityAt,
      cachedAt: data.cachedAt.present ? data.cachedAt.value : this.cachedAt,
      rawJson: data.rawJson.present ? data.rawJson.value : this.rawJson,
    );
  }

  @override
  String toString() {
    return (StringBuffer('CachedConversationRow(')
          ..write('id: $id, ')
          ..write('accountId: $accountId, ')
          ..write('botId: $botId, ')
          ..write('channelId: $channelId, ')
          ..write('kind: $kind, ')
          ..write('title: $title, ')
          ..write('parentId: $parentId, ')
          ..write('createdAt: $createdAt, ')
          ..write('lastActivityAt: $lastActivityAt, ')
          ..write('cachedAt: $cachedAt, ')
          ..write('rawJson: $rawJson')
          ..write(')'))
        .toString();
  }

  @override
  int get hashCode => Object.hash(
    id,
    accountId,
    botId,
    channelId,
    kind,
    title,
    parentId,
    createdAt,
    lastActivityAt,
    cachedAt,
    rawJson,
  );
  @override
  bool operator ==(Object other) =>
      identical(this, other) ||
      (other is CachedConversationRow &&
          other.id == this.id &&
          other.accountId == this.accountId &&
          other.botId == this.botId &&
          other.channelId == this.channelId &&
          other.kind == this.kind &&
          other.title == this.title &&
          other.parentId == this.parentId &&
          other.createdAt == this.createdAt &&
          other.lastActivityAt == this.lastActivityAt &&
          other.cachedAt == this.cachedAt &&
          other.rawJson == this.rawJson);
}

class CachedConversationsCompanion
    extends UpdateCompanion<CachedConversationRow> {
  final Value<String> id;
  final Value<String> accountId;
  final Value<String?> botId;
  final Value<String?> channelId;
  final Value<String?> kind;
  final Value<String?> title;
  final Value<String?> parentId;
  final Value<DateTime?> createdAt;
  final Value<DateTime?> lastActivityAt;
  final Value<DateTime> cachedAt;
  final Value<String> rawJson;
  final Value<int> rowid;
  const CachedConversationsCompanion({
    this.id = const Value.absent(),
    this.accountId = const Value.absent(),
    this.botId = const Value.absent(),
    this.channelId = const Value.absent(),
    this.kind = const Value.absent(),
    this.title = const Value.absent(),
    this.parentId = const Value.absent(),
    this.createdAt = const Value.absent(),
    this.lastActivityAt = const Value.absent(),
    this.cachedAt = const Value.absent(),
    this.rawJson = const Value.absent(),
    this.rowid = const Value.absent(),
  });
  CachedConversationsCompanion.insert({
    required String id,
    this.accountId = const Value.absent(),
    this.botId = const Value.absent(),
    this.channelId = const Value.absent(),
    this.kind = const Value.absent(),
    this.title = const Value.absent(),
    this.parentId = const Value.absent(),
    this.createdAt = const Value.absent(),
    this.lastActivityAt = const Value.absent(),
    required DateTime cachedAt,
    required String rawJson,
    this.rowid = const Value.absent(),
  }) : id = Value(id),
       cachedAt = Value(cachedAt),
       rawJson = Value(rawJson);
  static Insertable<CachedConversationRow> custom({
    Expression<String>? id,
    Expression<String>? accountId,
    Expression<String>? botId,
    Expression<String>? channelId,
    Expression<String>? kind,
    Expression<String>? title,
    Expression<String>? parentId,
    Expression<DateTime>? createdAt,
    Expression<DateTime>? lastActivityAt,
    Expression<DateTime>? cachedAt,
    Expression<String>? rawJson,
    Expression<int>? rowid,
  }) {
    return RawValuesInsertable({
      if (id != null) 'id': id,
      if (accountId != null) 'account_id': accountId,
      if (botId != null) 'bot_id': botId,
      if (channelId != null) 'channel_id': channelId,
      if (kind != null) 'kind': kind,
      if (title != null) 'title': title,
      if (parentId != null) 'parent_id': parentId,
      if (createdAt != null) 'created_at': createdAt,
      if (lastActivityAt != null) 'last_activity_at': lastActivityAt,
      if (cachedAt != null) 'cached_at': cachedAt,
      if (rawJson != null) 'raw_json': rawJson,
      if (rowid != null) 'rowid': rowid,
    });
  }

  CachedConversationsCompanion copyWith({
    Value<String>? id,
    Value<String>? accountId,
    Value<String?>? botId,
    Value<String?>? channelId,
    Value<String?>? kind,
    Value<String?>? title,
    Value<String?>? parentId,
    Value<DateTime?>? createdAt,
    Value<DateTime?>? lastActivityAt,
    Value<DateTime>? cachedAt,
    Value<String>? rawJson,
    Value<int>? rowid,
  }) {
    return CachedConversationsCompanion(
      id: id ?? this.id,
      accountId: accountId ?? this.accountId,
      botId: botId ?? this.botId,
      channelId: channelId ?? this.channelId,
      kind: kind ?? this.kind,
      title: title ?? this.title,
      parentId: parentId ?? this.parentId,
      createdAt: createdAt ?? this.createdAt,
      lastActivityAt: lastActivityAt ?? this.lastActivityAt,
      cachedAt: cachedAt ?? this.cachedAt,
      rawJson: rawJson ?? this.rawJson,
      rowid: rowid ?? this.rowid,
    );
  }

  @override
  Map<String, Expression> toColumns(bool nullToAbsent) {
    final map = <String, Expression>{};
    if (id.present) {
      map['id'] = Variable<String>(id.value);
    }
    if (accountId.present) {
      map['account_id'] = Variable<String>(accountId.value);
    }
    if (botId.present) {
      map['bot_id'] = Variable<String>(botId.value);
    }
    if (channelId.present) {
      map['channel_id'] = Variable<String>(channelId.value);
    }
    if (kind.present) {
      map['kind'] = Variable<String>(kind.value);
    }
    if (title.present) {
      map['title'] = Variable<String>(title.value);
    }
    if (parentId.present) {
      map['parent_id'] = Variable<String>(parentId.value);
    }
    if (createdAt.present) {
      map['created_at'] = Variable<DateTime>(createdAt.value);
    }
    if (lastActivityAt.present) {
      map['last_activity_at'] = Variable<DateTime>(lastActivityAt.value);
    }
    if (cachedAt.present) {
      map['cached_at'] = Variable<DateTime>(cachedAt.value);
    }
    if (rawJson.present) {
      map['raw_json'] = Variable<String>(rawJson.value);
    }
    if (rowid.present) {
      map['rowid'] = Variable<int>(rowid.value);
    }
    return map;
  }

  @override
  String toString() {
    return (StringBuffer('CachedConversationsCompanion(')
          ..write('id: $id, ')
          ..write('accountId: $accountId, ')
          ..write('botId: $botId, ')
          ..write('channelId: $channelId, ')
          ..write('kind: $kind, ')
          ..write('title: $title, ')
          ..write('parentId: $parentId, ')
          ..write('createdAt: $createdAt, ')
          ..write('lastActivityAt: $lastActivityAt, ')
          ..write('cachedAt: $cachedAt, ')
          ..write('rawJson: $rawJson, ')
          ..write('rowid: $rowid')
          ..write(')'))
        .toString();
  }
}

class $CachedMessagesTable extends CachedMessages
    with TableInfo<$CachedMessagesTable, CachedMessageRow> {
  @override
  final GeneratedDatabase attachedDatabase;
  final String? _alias;
  $CachedMessagesTable(this.attachedDatabase, [this._alias]);
  static const VerificationMeta _idMeta = const VerificationMeta('id');
  @override
  late final GeneratedColumn<String> id = GeneratedColumn<String>(
    'id',
    aliasedName,
    false,
    type: DriftSqlType.string,
    requiredDuringInsert: true,
  );
  static const VerificationMeta _accountIdMeta = const VerificationMeta(
    'accountId',
  );
  @override
  late final GeneratedColumn<String> accountId = GeneratedColumn<String>(
    'account_id',
    aliasedName,
    false,
    type: DriftSqlType.string,
    requiredDuringInsert: false,
    defaultValue: const Constant(''),
  );
  static const VerificationMeta _conversationIdMeta = const VerificationMeta(
    'conversationId',
  );
  @override
  late final GeneratedColumn<String> conversationId = GeneratedColumn<String>(
    'conversation_id',
    aliasedName,
    false,
    type: DriftSqlType.string,
    requiredDuringInsert: true,
  );
  static const VerificationMeta _roleMeta = const VerificationMeta('role');
  @override
  late final GeneratedColumn<String> role = GeneratedColumn<String>(
    'role',
    aliasedName,
    false,
    type: DriftSqlType.string,
    requiredDuringInsert: true,
  );
  static const VerificationMeta _blocksJsonMeta = const VerificationMeta(
    'blocksJson',
  );
  @override
  late final GeneratedColumn<String> blocksJson = GeneratedColumn<String>(
    'blocks_json',
    aliasedName,
    false,
    type: DriftSqlType.string,
    requiredDuringInsert: true,
  );
  static const VerificationMeta _runIdMeta = const VerificationMeta('runId');
  @override
  late final GeneratedColumn<String> runId = GeneratedColumn<String>(
    'run_id',
    aliasedName,
    true,
    type: DriftSqlType.string,
    requiredDuringInsert: false,
  );
  static const VerificationMeta _seqMeta = const VerificationMeta('seq');
  @override
  late final GeneratedColumn<int> seq = GeneratedColumn<int>(
    'seq',
    aliasedName,
    true,
    type: DriftSqlType.int,
    requiredDuringInsert: false,
  );
  static const VerificationMeta _createdAtMeta = const VerificationMeta(
    'createdAt',
  );
  @override
  late final GeneratedColumn<DateTime> createdAt = GeneratedColumn<DateTime>(
    'created_at',
    aliasedName,
    false,
    type: DriftSqlType.dateTime,
    requiredDuringInsert: true,
  );
  static const VerificationMeta _cachedAtMeta = const VerificationMeta(
    'cachedAt',
  );
  @override
  late final GeneratedColumn<DateTime> cachedAt = GeneratedColumn<DateTime>(
    'cached_at',
    aliasedName,
    false,
    type: DriftSqlType.dateTime,
    requiredDuringInsert: true,
  );
  @override
  List<GeneratedColumn> get $columns => [
    id,
    accountId,
    conversationId,
    role,
    blocksJson,
    runId,
    seq,
    createdAt,
    cachedAt,
  ];
  @override
  String get aliasedName => _alias ?? actualTableName;
  @override
  String get actualTableName => $name;
  static const String $name = 'cached_messages';
  @override
  VerificationContext validateIntegrity(
    Insertable<CachedMessageRow> instance, {
    bool isInserting = false,
  }) {
    final context = VerificationContext();
    final data = instance.toColumns(true);
    if (data.containsKey('id')) {
      context.handle(_idMeta, id.isAcceptableOrUnknown(data['id']!, _idMeta));
    } else if (isInserting) {
      context.missing(_idMeta);
    }
    if (data.containsKey('account_id')) {
      context.handle(
        _accountIdMeta,
        accountId.isAcceptableOrUnknown(data['account_id']!, _accountIdMeta),
      );
    }
    if (data.containsKey('conversation_id')) {
      context.handle(
        _conversationIdMeta,
        conversationId.isAcceptableOrUnknown(
          data['conversation_id']!,
          _conversationIdMeta,
        ),
      );
    } else if (isInserting) {
      context.missing(_conversationIdMeta);
    }
    if (data.containsKey('role')) {
      context.handle(
        _roleMeta,
        role.isAcceptableOrUnknown(data['role']!, _roleMeta),
      );
    } else if (isInserting) {
      context.missing(_roleMeta);
    }
    if (data.containsKey('blocks_json')) {
      context.handle(
        _blocksJsonMeta,
        blocksJson.isAcceptableOrUnknown(data['blocks_json']!, _blocksJsonMeta),
      );
    } else if (isInserting) {
      context.missing(_blocksJsonMeta);
    }
    if (data.containsKey('run_id')) {
      context.handle(
        _runIdMeta,
        runId.isAcceptableOrUnknown(data['run_id']!, _runIdMeta),
      );
    }
    if (data.containsKey('seq')) {
      context.handle(
        _seqMeta,
        seq.isAcceptableOrUnknown(data['seq']!, _seqMeta),
      );
    }
    if (data.containsKey('created_at')) {
      context.handle(
        _createdAtMeta,
        createdAt.isAcceptableOrUnknown(data['created_at']!, _createdAtMeta),
      );
    } else if (isInserting) {
      context.missing(_createdAtMeta);
    }
    if (data.containsKey('cached_at')) {
      context.handle(
        _cachedAtMeta,
        cachedAt.isAcceptableOrUnknown(data['cached_at']!, _cachedAtMeta),
      );
    } else if (isInserting) {
      context.missing(_cachedAtMeta);
    }
    return context;
  }

  @override
  Set<GeneratedColumn> get $primaryKey => {accountId, id};
  @override
  CachedMessageRow map(Map<String, dynamic> data, {String? tablePrefix}) {
    final effectivePrefix = tablePrefix != null ? '$tablePrefix.' : '';
    return CachedMessageRow(
      id: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}id'],
      )!,
      accountId: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}account_id'],
      )!,
      conversationId: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}conversation_id'],
      )!,
      role: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}role'],
      )!,
      blocksJson: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}blocks_json'],
      )!,
      runId: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}run_id'],
      ),
      seq: attachedDatabase.typeMapping.read(
        DriftSqlType.int,
        data['${effectivePrefix}seq'],
      ),
      createdAt: attachedDatabase.typeMapping.read(
        DriftSqlType.dateTime,
        data['${effectivePrefix}created_at'],
      )!,
      cachedAt: attachedDatabase.typeMapping.read(
        DriftSqlType.dateTime,
        data['${effectivePrefix}cached_at'],
      )!,
    );
  }

  @override
  $CachedMessagesTable createAlias(String alias) {
    return $CachedMessagesTable(attachedDatabase, alias);
  }
}

class CachedMessageRow extends DataClass
    implements Insertable<CachedMessageRow> {
  final String id;
  final String accountId;
  final String conversationId;
  final String role;
  final String blocksJson;
  final String? runId;
  final int? seq;
  final DateTime createdAt;
  final DateTime cachedAt;
  const CachedMessageRow({
    required this.id,
    required this.accountId,
    required this.conversationId,
    required this.role,
    required this.blocksJson,
    this.runId,
    this.seq,
    required this.createdAt,
    required this.cachedAt,
  });
  @override
  Map<String, Expression> toColumns(bool nullToAbsent) {
    final map = <String, Expression>{};
    map['id'] = Variable<String>(id);
    map['account_id'] = Variable<String>(accountId);
    map['conversation_id'] = Variable<String>(conversationId);
    map['role'] = Variable<String>(role);
    map['blocks_json'] = Variable<String>(blocksJson);
    if (!nullToAbsent || runId != null) {
      map['run_id'] = Variable<String>(runId);
    }
    if (!nullToAbsent || seq != null) {
      map['seq'] = Variable<int>(seq);
    }
    map['created_at'] = Variable<DateTime>(createdAt);
    map['cached_at'] = Variable<DateTime>(cachedAt);
    return map;
  }

  CachedMessagesCompanion toCompanion(bool nullToAbsent) {
    return CachedMessagesCompanion(
      id: Value(id),
      accountId: Value(accountId),
      conversationId: Value(conversationId),
      role: Value(role),
      blocksJson: Value(blocksJson),
      runId: runId == null && nullToAbsent
          ? const Value.absent()
          : Value(runId),
      seq: seq == null && nullToAbsent ? const Value.absent() : Value(seq),
      createdAt: Value(createdAt),
      cachedAt: Value(cachedAt),
    );
  }

  factory CachedMessageRow.fromJson(
    Map<String, dynamic> json, {
    ValueSerializer? serializer,
  }) {
    serializer ??= driftRuntimeOptions.defaultSerializer;
    return CachedMessageRow(
      id: serializer.fromJson<String>(json['id']),
      accountId: serializer.fromJson<String>(json['accountId']),
      conversationId: serializer.fromJson<String>(json['conversationId']),
      role: serializer.fromJson<String>(json['role']),
      blocksJson: serializer.fromJson<String>(json['blocksJson']),
      runId: serializer.fromJson<String?>(json['runId']),
      seq: serializer.fromJson<int?>(json['seq']),
      createdAt: serializer.fromJson<DateTime>(json['createdAt']),
      cachedAt: serializer.fromJson<DateTime>(json['cachedAt']),
    );
  }
  @override
  Map<String, dynamic> toJson({ValueSerializer? serializer}) {
    serializer ??= driftRuntimeOptions.defaultSerializer;
    return <String, dynamic>{
      'id': serializer.toJson<String>(id),
      'accountId': serializer.toJson<String>(accountId),
      'conversationId': serializer.toJson<String>(conversationId),
      'role': serializer.toJson<String>(role),
      'blocksJson': serializer.toJson<String>(blocksJson),
      'runId': serializer.toJson<String?>(runId),
      'seq': serializer.toJson<int?>(seq),
      'createdAt': serializer.toJson<DateTime>(createdAt),
      'cachedAt': serializer.toJson<DateTime>(cachedAt),
    };
  }

  CachedMessageRow copyWith({
    String? id,
    String? accountId,
    String? conversationId,
    String? role,
    String? blocksJson,
    Value<String?> runId = const Value.absent(),
    Value<int?> seq = const Value.absent(),
    DateTime? createdAt,
    DateTime? cachedAt,
  }) => CachedMessageRow(
    id: id ?? this.id,
    accountId: accountId ?? this.accountId,
    conversationId: conversationId ?? this.conversationId,
    role: role ?? this.role,
    blocksJson: blocksJson ?? this.blocksJson,
    runId: runId.present ? runId.value : this.runId,
    seq: seq.present ? seq.value : this.seq,
    createdAt: createdAt ?? this.createdAt,
    cachedAt: cachedAt ?? this.cachedAt,
  );
  CachedMessageRow copyWithCompanion(CachedMessagesCompanion data) {
    return CachedMessageRow(
      id: data.id.present ? data.id.value : this.id,
      accountId: data.accountId.present ? data.accountId.value : this.accountId,
      conversationId: data.conversationId.present
          ? data.conversationId.value
          : this.conversationId,
      role: data.role.present ? data.role.value : this.role,
      blocksJson: data.blocksJson.present
          ? data.blocksJson.value
          : this.blocksJson,
      runId: data.runId.present ? data.runId.value : this.runId,
      seq: data.seq.present ? data.seq.value : this.seq,
      createdAt: data.createdAt.present ? data.createdAt.value : this.createdAt,
      cachedAt: data.cachedAt.present ? data.cachedAt.value : this.cachedAt,
    );
  }

  @override
  String toString() {
    return (StringBuffer('CachedMessageRow(')
          ..write('id: $id, ')
          ..write('accountId: $accountId, ')
          ..write('conversationId: $conversationId, ')
          ..write('role: $role, ')
          ..write('blocksJson: $blocksJson, ')
          ..write('runId: $runId, ')
          ..write('seq: $seq, ')
          ..write('createdAt: $createdAt, ')
          ..write('cachedAt: $cachedAt')
          ..write(')'))
        .toString();
  }

  @override
  int get hashCode => Object.hash(
    id,
    accountId,
    conversationId,
    role,
    blocksJson,
    runId,
    seq,
    createdAt,
    cachedAt,
  );
  @override
  bool operator ==(Object other) =>
      identical(this, other) ||
      (other is CachedMessageRow &&
          other.id == this.id &&
          other.accountId == this.accountId &&
          other.conversationId == this.conversationId &&
          other.role == this.role &&
          other.blocksJson == this.blocksJson &&
          other.runId == this.runId &&
          other.seq == this.seq &&
          other.createdAt == this.createdAt &&
          other.cachedAt == this.cachedAt);
}

class CachedMessagesCompanion extends UpdateCompanion<CachedMessageRow> {
  final Value<String> id;
  final Value<String> accountId;
  final Value<String> conversationId;
  final Value<String> role;
  final Value<String> blocksJson;
  final Value<String?> runId;
  final Value<int?> seq;
  final Value<DateTime> createdAt;
  final Value<DateTime> cachedAt;
  final Value<int> rowid;
  const CachedMessagesCompanion({
    this.id = const Value.absent(),
    this.accountId = const Value.absent(),
    this.conversationId = const Value.absent(),
    this.role = const Value.absent(),
    this.blocksJson = const Value.absent(),
    this.runId = const Value.absent(),
    this.seq = const Value.absent(),
    this.createdAt = const Value.absent(),
    this.cachedAt = const Value.absent(),
    this.rowid = const Value.absent(),
  });
  CachedMessagesCompanion.insert({
    required String id,
    this.accountId = const Value.absent(),
    required String conversationId,
    required String role,
    required String blocksJson,
    this.runId = const Value.absent(),
    this.seq = const Value.absent(),
    required DateTime createdAt,
    required DateTime cachedAt,
    this.rowid = const Value.absent(),
  }) : id = Value(id),
       conversationId = Value(conversationId),
       role = Value(role),
       blocksJson = Value(blocksJson),
       createdAt = Value(createdAt),
       cachedAt = Value(cachedAt);
  static Insertable<CachedMessageRow> custom({
    Expression<String>? id,
    Expression<String>? accountId,
    Expression<String>? conversationId,
    Expression<String>? role,
    Expression<String>? blocksJson,
    Expression<String>? runId,
    Expression<int>? seq,
    Expression<DateTime>? createdAt,
    Expression<DateTime>? cachedAt,
    Expression<int>? rowid,
  }) {
    return RawValuesInsertable({
      if (id != null) 'id': id,
      if (accountId != null) 'account_id': accountId,
      if (conversationId != null) 'conversation_id': conversationId,
      if (role != null) 'role': role,
      if (blocksJson != null) 'blocks_json': blocksJson,
      if (runId != null) 'run_id': runId,
      if (seq != null) 'seq': seq,
      if (createdAt != null) 'created_at': createdAt,
      if (cachedAt != null) 'cached_at': cachedAt,
      if (rowid != null) 'rowid': rowid,
    });
  }

  CachedMessagesCompanion copyWith({
    Value<String>? id,
    Value<String>? accountId,
    Value<String>? conversationId,
    Value<String>? role,
    Value<String>? blocksJson,
    Value<String?>? runId,
    Value<int?>? seq,
    Value<DateTime>? createdAt,
    Value<DateTime>? cachedAt,
    Value<int>? rowid,
  }) {
    return CachedMessagesCompanion(
      id: id ?? this.id,
      accountId: accountId ?? this.accountId,
      conversationId: conversationId ?? this.conversationId,
      role: role ?? this.role,
      blocksJson: blocksJson ?? this.blocksJson,
      runId: runId ?? this.runId,
      seq: seq ?? this.seq,
      createdAt: createdAt ?? this.createdAt,
      cachedAt: cachedAt ?? this.cachedAt,
      rowid: rowid ?? this.rowid,
    );
  }

  @override
  Map<String, Expression> toColumns(bool nullToAbsent) {
    final map = <String, Expression>{};
    if (id.present) {
      map['id'] = Variable<String>(id.value);
    }
    if (accountId.present) {
      map['account_id'] = Variable<String>(accountId.value);
    }
    if (conversationId.present) {
      map['conversation_id'] = Variable<String>(conversationId.value);
    }
    if (role.present) {
      map['role'] = Variable<String>(role.value);
    }
    if (blocksJson.present) {
      map['blocks_json'] = Variable<String>(blocksJson.value);
    }
    if (runId.present) {
      map['run_id'] = Variable<String>(runId.value);
    }
    if (seq.present) {
      map['seq'] = Variable<int>(seq.value);
    }
    if (createdAt.present) {
      map['created_at'] = Variable<DateTime>(createdAt.value);
    }
    if (cachedAt.present) {
      map['cached_at'] = Variable<DateTime>(cachedAt.value);
    }
    if (rowid.present) {
      map['rowid'] = Variable<int>(rowid.value);
    }
    return map;
  }

  @override
  String toString() {
    return (StringBuffer('CachedMessagesCompanion(')
          ..write('id: $id, ')
          ..write('accountId: $accountId, ')
          ..write('conversationId: $conversationId, ')
          ..write('role: $role, ')
          ..write('blocksJson: $blocksJson, ')
          ..write('runId: $runId, ')
          ..write('seq: $seq, ')
          ..write('createdAt: $createdAt, ')
          ..write('cachedAt: $cachedAt, ')
          ..write('rowid: $rowid')
          ..write(')'))
        .toString();
  }
}

class $CachedApprovalsTable extends CachedApprovals
    with TableInfo<$CachedApprovalsTable, CachedApprovalRow> {
  @override
  final GeneratedDatabase attachedDatabase;
  final String? _alias;
  $CachedApprovalsTable(this.attachedDatabase, [this._alias]);
  static const VerificationMeta _idMeta = const VerificationMeta('id');
  @override
  late final GeneratedColumn<String> id = GeneratedColumn<String>(
    'id',
    aliasedName,
    false,
    type: DriftSqlType.string,
    requiredDuringInsert: true,
  );
  static const VerificationMeta _accountIdMeta = const VerificationMeta(
    'accountId',
  );
  @override
  late final GeneratedColumn<String> accountId = GeneratedColumn<String>(
    'account_id',
    aliasedName,
    false,
    type: DriftSqlType.string,
    requiredDuringInsert: false,
    defaultValue: const Constant(''),
  );
  static const VerificationMeta _runIdMeta = const VerificationMeta('runId');
  @override
  late final GeneratedColumn<String> runId = GeneratedColumn<String>(
    'run_id',
    aliasedName,
    true,
    type: DriftSqlType.string,
    requiredDuringInsert: false,
  );
  static const VerificationMeta _toolCallIdMeta = const VerificationMeta(
    'toolCallId',
  );
  @override
  late final GeneratedColumn<String> toolCallId = GeneratedColumn<String>(
    'tool_call_id',
    aliasedName,
    true,
    type: DriftSqlType.string,
    requiredDuringInsert: false,
  );
  static const VerificationMeta _kindMeta = const VerificationMeta('kind');
  @override
  late final GeneratedColumn<String> kind = GeneratedColumn<String>(
    'kind',
    aliasedName,
    true,
    type: DriftSqlType.string,
    requiredDuringInsert: false,
  );
  static const VerificationMeta _summaryMeta = const VerificationMeta(
    'summary',
  );
  @override
  late final GeneratedColumn<String> summary = GeneratedColumn<String>(
    'summary',
    aliasedName,
    true,
    type: DriftSqlType.string,
    requiredDuringInsert: false,
  );
  static const VerificationMeta _detailJsonMeta = const VerificationMeta(
    'detailJson',
  );
  @override
  late final GeneratedColumn<String> detailJson = GeneratedColumn<String>(
    'detail_json',
    aliasedName,
    true,
    type: DriftSqlType.string,
    requiredDuringInsert: false,
  );
  static const VerificationMeta _statusMeta = const VerificationMeta('status');
  @override
  late final GeneratedColumn<String> status = GeneratedColumn<String>(
    'status',
    aliasedName,
    true,
    type: DriftSqlType.string,
    requiredDuringInsert: false,
  );
  static const VerificationMeta _answerMeta = const VerificationMeta('answer');
  @override
  late final GeneratedColumn<String> answer = GeneratedColumn<String>(
    'answer',
    aliasedName,
    true,
    type: DriftSqlType.string,
    requiredDuringInsert: false,
  );
  static const VerificationMeta _answeredByMeta = const VerificationMeta(
    'answeredBy',
  );
  @override
  late final GeneratedColumn<String> answeredBy = GeneratedColumn<String>(
    'answered_by',
    aliasedName,
    true,
    type: DriftSqlType.string,
    requiredDuringInsert: false,
  );
  static const VerificationMeta _answeredAtMeta = const VerificationMeta(
    'answeredAt',
  );
  @override
  late final GeneratedColumn<DateTime> answeredAt = GeneratedColumn<DateTime>(
    'answered_at',
    aliasedName,
    true,
    type: DriftSqlType.dateTime,
    requiredDuringInsert: false,
  );
  static const VerificationMeta _createdAtMeta = const VerificationMeta(
    'createdAt',
  );
  @override
  late final GeneratedColumn<DateTime> createdAt = GeneratedColumn<DateTime>(
    'created_at',
    aliasedName,
    true,
    type: DriftSqlType.dateTime,
    requiredDuringInsert: false,
  );
  static const VerificationMeta _cachedAtMeta = const VerificationMeta(
    'cachedAt',
  );
  @override
  late final GeneratedColumn<DateTime> cachedAt = GeneratedColumn<DateTime>(
    'cached_at',
    aliasedName,
    false,
    type: DriftSqlType.dateTime,
    requiredDuringInsert: true,
  );
  static const VerificationMeta _rawJsonMeta = const VerificationMeta(
    'rawJson',
  );
  @override
  late final GeneratedColumn<String> rawJson = GeneratedColumn<String>(
    'raw_json',
    aliasedName,
    false,
    type: DriftSqlType.string,
    requiredDuringInsert: true,
  );
  @override
  List<GeneratedColumn> get $columns => [
    id,
    accountId,
    runId,
    toolCallId,
    kind,
    summary,
    detailJson,
    status,
    answer,
    answeredBy,
    answeredAt,
    createdAt,
    cachedAt,
    rawJson,
  ];
  @override
  String get aliasedName => _alias ?? actualTableName;
  @override
  String get actualTableName => $name;
  static const String $name = 'cached_approvals';
  @override
  VerificationContext validateIntegrity(
    Insertable<CachedApprovalRow> instance, {
    bool isInserting = false,
  }) {
    final context = VerificationContext();
    final data = instance.toColumns(true);
    if (data.containsKey('id')) {
      context.handle(_idMeta, id.isAcceptableOrUnknown(data['id']!, _idMeta));
    } else if (isInserting) {
      context.missing(_idMeta);
    }
    if (data.containsKey('account_id')) {
      context.handle(
        _accountIdMeta,
        accountId.isAcceptableOrUnknown(data['account_id']!, _accountIdMeta),
      );
    }
    if (data.containsKey('run_id')) {
      context.handle(
        _runIdMeta,
        runId.isAcceptableOrUnknown(data['run_id']!, _runIdMeta),
      );
    }
    if (data.containsKey('tool_call_id')) {
      context.handle(
        _toolCallIdMeta,
        toolCallId.isAcceptableOrUnknown(
          data['tool_call_id']!,
          _toolCallIdMeta,
        ),
      );
    }
    if (data.containsKey('kind')) {
      context.handle(
        _kindMeta,
        kind.isAcceptableOrUnknown(data['kind']!, _kindMeta),
      );
    }
    if (data.containsKey('summary')) {
      context.handle(
        _summaryMeta,
        summary.isAcceptableOrUnknown(data['summary']!, _summaryMeta),
      );
    }
    if (data.containsKey('detail_json')) {
      context.handle(
        _detailJsonMeta,
        detailJson.isAcceptableOrUnknown(data['detail_json']!, _detailJsonMeta),
      );
    }
    if (data.containsKey('status')) {
      context.handle(
        _statusMeta,
        status.isAcceptableOrUnknown(data['status']!, _statusMeta),
      );
    }
    if (data.containsKey('answer')) {
      context.handle(
        _answerMeta,
        answer.isAcceptableOrUnknown(data['answer']!, _answerMeta),
      );
    }
    if (data.containsKey('answered_by')) {
      context.handle(
        _answeredByMeta,
        answeredBy.isAcceptableOrUnknown(data['answered_by']!, _answeredByMeta),
      );
    }
    if (data.containsKey('answered_at')) {
      context.handle(
        _answeredAtMeta,
        answeredAt.isAcceptableOrUnknown(data['answered_at']!, _answeredAtMeta),
      );
    }
    if (data.containsKey('created_at')) {
      context.handle(
        _createdAtMeta,
        createdAt.isAcceptableOrUnknown(data['created_at']!, _createdAtMeta),
      );
    }
    if (data.containsKey('cached_at')) {
      context.handle(
        _cachedAtMeta,
        cachedAt.isAcceptableOrUnknown(data['cached_at']!, _cachedAtMeta),
      );
    } else if (isInserting) {
      context.missing(_cachedAtMeta);
    }
    if (data.containsKey('raw_json')) {
      context.handle(
        _rawJsonMeta,
        rawJson.isAcceptableOrUnknown(data['raw_json']!, _rawJsonMeta),
      );
    } else if (isInserting) {
      context.missing(_rawJsonMeta);
    }
    return context;
  }

  @override
  Set<GeneratedColumn> get $primaryKey => {accountId, id};
  @override
  CachedApprovalRow map(Map<String, dynamic> data, {String? tablePrefix}) {
    final effectivePrefix = tablePrefix != null ? '$tablePrefix.' : '';
    return CachedApprovalRow(
      id: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}id'],
      )!,
      accountId: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}account_id'],
      )!,
      runId: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}run_id'],
      ),
      toolCallId: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}tool_call_id'],
      ),
      kind: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}kind'],
      ),
      summary: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}summary'],
      ),
      detailJson: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}detail_json'],
      ),
      status: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}status'],
      ),
      answer: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}answer'],
      ),
      answeredBy: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}answered_by'],
      ),
      answeredAt: attachedDatabase.typeMapping.read(
        DriftSqlType.dateTime,
        data['${effectivePrefix}answered_at'],
      ),
      createdAt: attachedDatabase.typeMapping.read(
        DriftSqlType.dateTime,
        data['${effectivePrefix}created_at'],
      ),
      cachedAt: attachedDatabase.typeMapping.read(
        DriftSqlType.dateTime,
        data['${effectivePrefix}cached_at'],
      )!,
      rawJson: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}raw_json'],
      )!,
    );
  }

  @override
  $CachedApprovalsTable createAlias(String alias) {
    return $CachedApprovalsTable(attachedDatabase, alias);
  }
}

class CachedApprovalRow extends DataClass
    implements Insertable<CachedApprovalRow> {
  final String id;
  final String accountId;
  final String? runId;
  final String? toolCallId;
  final String? kind;
  final String? summary;
  final String? detailJson;
  final String? status;
  final String? answer;
  final String? answeredBy;
  final DateTime? answeredAt;
  final DateTime? createdAt;
  final DateTime cachedAt;
  final String rawJson;
  const CachedApprovalRow({
    required this.id,
    required this.accountId,
    this.runId,
    this.toolCallId,
    this.kind,
    this.summary,
    this.detailJson,
    this.status,
    this.answer,
    this.answeredBy,
    this.answeredAt,
    this.createdAt,
    required this.cachedAt,
    required this.rawJson,
  });
  @override
  Map<String, Expression> toColumns(bool nullToAbsent) {
    final map = <String, Expression>{};
    map['id'] = Variable<String>(id);
    map['account_id'] = Variable<String>(accountId);
    if (!nullToAbsent || runId != null) {
      map['run_id'] = Variable<String>(runId);
    }
    if (!nullToAbsent || toolCallId != null) {
      map['tool_call_id'] = Variable<String>(toolCallId);
    }
    if (!nullToAbsent || kind != null) {
      map['kind'] = Variable<String>(kind);
    }
    if (!nullToAbsent || summary != null) {
      map['summary'] = Variable<String>(summary);
    }
    if (!nullToAbsent || detailJson != null) {
      map['detail_json'] = Variable<String>(detailJson);
    }
    if (!nullToAbsent || status != null) {
      map['status'] = Variable<String>(status);
    }
    if (!nullToAbsent || answer != null) {
      map['answer'] = Variable<String>(answer);
    }
    if (!nullToAbsent || answeredBy != null) {
      map['answered_by'] = Variable<String>(answeredBy);
    }
    if (!nullToAbsent || answeredAt != null) {
      map['answered_at'] = Variable<DateTime>(answeredAt);
    }
    if (!nullToAbsent || createdAt != null) {
      map['created_at'] = Variable<DateTime>(createdAt);
    }
    map['cached_at'] = Variable<DateTime>(cachedAt);
    map['raw_json'] = Variable<String>(rawJson);
    return map;
  }

  CachedApprovalsCompanion toCompanion(bool nullToAbsent) {
    return CachedApprovalsCompanion(
      id: Value(id),
      accountId: Value(accountId),
      runId: runId == null && nullToAbsent
          ? const Value.absent()
          : Value(runId),
      toolCallId: toolCallId == null && nullToAbsent
          ? const Value.absent()
          : Value(toolCallId),
      kind: kind == null && nullToAbsent ? const Value.absent() : Value(kind),
      summary: summary == null && nullToAbsent
          ? const Value.absent()
          : Value(summary),
      detailJson: detailJson == null && nullToAbsent
          ? const Value.absent()
          : Value(detailJson),
      status: status == null && nullToAbsent
          ? const Value.absent()
          : Value(status),
      answer: answer == null && nullToAbsent
          ? const Value.absent()
          : Value(answer),
      answeredBy: answeredBy == null && nullToAbsent
          ? const Value.absent()
          : Value(answeredBy),
      answeredAt: answeredAt == null && nullToAbsent
          ? const Value.absent()
          : Value(answeredAt),
      createdAt: createdAt == null && nullToAbsent
          ? const Value.absent()
          : Value(createdAt),
      cachedAt: Value(cachedAt),
      rawJson: Value(rawJson),
    );
  }

  factory CachedApprovalRow.fromJson(
    Map<String, dynamic> json, {
    ValueSerializer? serializer,
  }) {
    serializer ??= driftRuntimeOptions.defaultSerializer;
    return CachedApprovalRow(
      id: serializer.fromJson<String>(json['id']),
      accountId: serializer.fromJson<String>(json['accountId']),
      runId: serializer.fromJson<String?>(json['runId']),
      toolCallId: serializer.fromJson<String?>(json['toolCallId']),
      kind: serializer.fromJson<String?>(json['kind']),
      summary: serializer.fromJson<String?>(json['summary']),
      detailJson: serializer.fromJson<String?>(json['detailJson']),
      status: serializer.fromJson<String?>(json['status']),
      answer: serializer.fromJson<String?>(json['answer']),
      answeredBy: serializer.fromJson<String?>(json['answeredBy']),
      answeredAt: serializer.fromJson<DateTime?>(json['answeredAt']),
      createdAt: serializer.fromJson<DateTime?>(json['createdAt']),
      cachedAt: serializer.fromJson<DateTime>(json['cachedAt']),
      rawJson: serializer.fromJson<String>(json['rawJson']),
    );
  }
  @override
  Map<String, dynamic> toJson({ValueSerializer? serializer}) {
    serializer ??= driftRuntimeOptions.defaultSerializer;
    return <String, dynamic>{
      'id': serializer.toJson<String>(id),
      'accountId': serializer.toJson<String>(accountId),
      'runId': serializer.toJson<String?>(runId),
      'toolCallId': serializer.toJson<String?>(toolCallId),
      'kind': serializer.toJson<String?>(kind),
      'summary': serializer.toJson<String?>(summary),
      'detailJson': serializer.toJson<String?>(detailJson),
      'status': serializer.toJson<String?>(status),
      'answer': serializer.toJson<String?>(answer),
      'answeredBy': serializer.toJson<String?>(answeredBy),
      'answeredAt': serializer.toJson<DateTime?>(answeredAt),
      'createdAt': serializer.toJson<DateTime?>(createdAt),
      'cachedAt': serializer.toJson<DateTime>(cachedAt),
      'rawJson': serializer.toJson<String>(rawJson),
    };
  }

  CachedApprovalRow copyWith({
    String? id,
    String? accountId,
    Value<String?> runId = const Value.absent(),
    Value<String?> toolCallId = const Value.absent(),
    Value<String?> kind = const Value.absent(),
    Value<String?> summary = const Value.absent(),
    Value<String?> detailJson = const Value.absent(),
    Value<String?> status = const Value.absent(),
    Value<String?> answer = const Value.absent(),
    Value<String?> answeredBy = const Value.absent(),
    Value<DateTime?> answeredAt = const Value.absent(),
    Value<DateTime?> createdAt = const Value.absent(),
    DateTime? cachedAt,
    String? rawJson,
  }) => CachedApprovalRow(
    id: id ?? this.id,
    accountId: accountId ?? this.accountId,
    runId: runId.present ? runId.value : this.runId,
    toolCallId: toolCallId.present ? toolCallId.value : this.toolCallId,
    kind: kind.present ? kind.value : this.kind,
    summary: summary.present ? summary.value : this.summary,
    detailJson: detailJson.present ? detailJson.value : this.detailJson,
    status: status.present ? status.value : this.status,
    answer: answer.present ? answer.value : this.answer,
    answeredBy: answeredBy.present ? answeredBy.value : this.answeredBy,
    answeredAt: answeredAt.present ? answeredAt.value : this.answeredAt,
    createdAt: createdAt.present ? createdAt.value : this.createdAt,
    cachedAt: cachedAt ?? this.cachedAt,
    rawJson: rawJson ?? this.rawJson,
  );
  CachedApprovalRow copyWithCompanion(CachedApprovalsCompanion data) {
    return CachedApprovalRow(
      id: data.id.present ? data.id.value : this.id,
      accountId: data.accountId.present ? data.accountId.value : this.accountId,
      runId: data.runId.present ? data.runId.value : this.runId,
      toolCallId: data.toolCallId.present
          ? data.toolCallId.value
          : this.toolCallId,
      kind: data.kind.present ? data.kind.value : this.kind,
      summary: data.summary.present ? data.summary.value : this.summary,
      detailJson: data.detailJson.present
          ? data.detailJson.value
          : this.detailJson,
      status: data.status.present ? data.status.value : this.status,
      answer: data.answer.present ? data.answer.value : this.answer,
      answeredBy: data.answeredBy.present
          ? data.answeredBy.value
          : this.answeredBy,
      answeredAt: data.answeredAt.present
          ? data.answeredAt.value
          : this.answeredAt,
      createdAt: data.createdAt.present ? data.createdAt.value : this.createdAt,
      cachedAt: data.cachedAt.present ? data.cachedAt.value : this.cachedAt,
      rawJson: data.rawJson.present ? data.rawJson.value : this.rawJson,
    );
  }

  @override
  String toString() {
    return (StringBuffer('CachedApprovalRow(')
          ..write('id: $id, ')
          ..write('accountId: $accountId, ')
          ..write('runId: $runId, ')
          ..write('toolCallId: $toolCallId, ')
          ..write('kind: $kind, ')
          ..write('summary: $summary, ')
          ..write('detailJson: $detailJson, ')
          ..write('status: $status, ')
          ..write('answer: $answer, ')
          ..write('answeredBy: $answeredBy, ')
          ..write('answeredAt: $answeredAt, ')
          ..write('createdAt: $createdAt, ')
          ..write('cachedAt: $cachedAt, ')
          ..write('rawJson: $rawJson')
          ..write(')'))
        .toString();
  }

  @override
  int get hashCode => Object.hash(
    id,
    accountId,
    runId,
    toolCallId,
    kind,
    summary,
    detailJson,
    status,
    answer,
    answeredBy,
    answeredAt,
    createdAt,
    cachedAt,
    rawJson,
  );
  @override
  bool operator ==(Object other) =>
      identical(this, other) ||
      (other is CachedApprovalRow &&
          other.id == this.id &&
          other.accountId == this.accountId &&
          other.runId == this.runId &&
          other.toolCallId == this.toolCallId &&
          other.kind == this.kind &&
          other.summary == this.summary &&
          other.detailJson == this.detailJson &&
          other.status == this.status &&
          other.answer == this.answer &&
          other.answeredBy == this.answeredBy &&
          other.answeredAt == this.answeredAt &&
          other.createdAt == this.createdAt &&
          other.cachedAt == this.cachedAt &&
          other.rawJson == this.rawJson);
}

class CachedApprovalsCompanion extends UpdateCompanion<CachedApprovalRow> {
  final Value<String> id;
  final Value<String> accountId;
  final Value<String?> runId;
  final Value<String?> toolCallId;
  final Value<String?> kind;
  final Value<String?> summary;
  final Value<String?> detailJson;
  final Value<String?> status;
  final Value<String?> answer;
  final Value<String?> answeredBy;
  final Value<DateTime?> answeredAt;
  final Value<DateTime?> createdAt;
  final Value<DateTime> cachedAt;
  final Value<String> rawJson;
  final Value<int> rowid;
  const CachedApprovalsCompanion({
    this.id = const Value.absent(),
    this.accountId = const Value.absent(),
    this.runId = const Value.absent(),
    this.toolCallId = const Value.absent(),
    this.kind = const Value.absent(),
    this.summary = const Value.absent(),
    this.detailJson = const Value.absent(),
    this.status = const Value.absent(),
    this.answer = const Value.absent(),
    this.answeredBy = const Value.absent(),
    this.answeredAt = const Value.absent(),
    this.createdAt = const Value.absent(),
    this.cachedAt = const Value.absent(),
    this.rawJson = const Value.absent(),
    this.rowid = const Value.absent(),
  });
  CachedApprovalsCompanion.insert({
    required String id,
    this.accountId = const Value.absent(),
    this.runId = const Value.absent(),
    this.toolCallId = const Value.absent(),
    this.kind = const Value.absent(),
    this.summary = const Value.absent(),
    this.detailJson = const Value.absent(),
    this.status = const Value.absent(),
    this.answer = const Value.absent(),
    this.answeredBy = const Value.absent(),
    this.answeredAt = const Value.absent(),
    this.createdAt = const Value.absent(),
    required DateTime cachedAt,
    required String rawJson,
    this.rowid = const Value.absent(),
  }) : id = Value(id),
       cachedAt = Value(cachedAt),
       rawJson = Value(rawJson);
  static Insertable<CachedApprovalRow> custom({
    Expression<String>? id,
    Expression<String>? accountId,
    Expression<String>? runId,
    Expression<String>? toolCallId,
    Expression<String>? kind,
    Expression<String>? summary,
    Expression<String>? detailJson,
    Expression<String>? status,
    Expression<String>? answer,
    Expression<String>? answeredBy,
    Expression<DateTime>? answeredAt,
    Expression<DateTime>? createdAt,
    Expression<DateTime>? cachedAt,
    Expression<String>? rawJson,
    Expression<int>? rowid,
  }) {
    return RawValuesInsertable({
      if (id != null) 'id': id,
      if (accountId != null) 'account_id': accountId,
      if (runId != null) 'run_id': runId,
      if (toolCallId != null) 'tool_call_id': toolCallId,
      if (kind != null) 'kind': kind,
      if (summary != null) 'summary': summary,
      if (detailJson != null) 'detail_json': detailJson,
      if (status != null) 'status': status,
      if (answer != null) 'answer': answer,
      if (answeredBy != null) 'answered_by': answeredBy,
      if (answeredAt != null) 'answered_at': answeredAt,
      if (createdAt != null) 'created_at': createdAt,
      if (cachedAt != null) 'cached_at': cachedAt,
      if (rawJson != null) 'raw_json': rawJson,
      if (rowid != null) 'rowid': rowid,
    });
  }

  CachedApprovalsCompanion copyWith({
    Value<String>? id,
    Value<String>? accountId,
    Value<String?>? runId,
    Value<String?>? toolCallId,
    Value<String?>? kind,
    Value<String?>? summary,
    Value<String?>? detailJson,
    Value<String?>? status,
    Value<String?>? answer,
    Value<String?>? answeredBy,
    Value<DateTime?>? answeredAt,
    Value<DateTime?>? createdAt,
    Value<DateTime>? cachedAt,
    Value<String>? rawJson,
    Value<int>? rowid,
  }) {
    return CachedApprovalsCompanion(
      id: id ?? this.id,
      accountId: accountId ?? this.accountId,
      runId: runId ?? this.runId,
      toolCallId: toolCallId ?? this.toolCallId,
      kind: kind ?? this.kind,
      summary: summary ?? this.summary,
      detailJson: detailJson ?? this.detailJson,
      status: status ?? this.status,
      answer: answer ?? this.answer,
      answeredBy: answeredBy ?? this.answeredBy,
      answeredAt: answeredAt ?? this.answeredAt,
      createdAt: createdAt ?? this.createdAt,
      cachedAt: cachedAt ?? this.cachedAt,
      rawJson: rawJson ?? this.rawJson,
      rowid: rowid ?? this.rowid,
    );
  }

  @override
  Map<String, Expression> toColumns(bool nullToAbsent) {
    final map = <String, Expression>{};
    if (id.present) {
      map['id'] = Variable<String>(id.value);
    }
    if (accountId.present) {
      map['account_id'] = Variable<String>(accountId.value);
    }
    if (runId.present) {
      map['run_id'] = Variable<String>(runId.value);
    }
    if (toolCallId.present) {
      map['tool_call_id'] = Variable<String>(toolCallId.value);
    }
    if (kind.present) {
      map['kind'] = Variable<String>(kind.value);
    }
    if (summary.present) {
      map['summary'] = Variable<String>(summary.value);
    }
    if (detailJson.present) {
      map['detail_json'] = Variable<String>(detailJson.value);
    }
    if (status.present) {
      map['status'] = Variable<String>(status.value);
    }
    if (answer.present) {
      map['answer'] = Variable<String>(answer.value);
    }
    if (answeredBy.present) {
      map['answered_by'] = Variable<String>(answeredBy.value);
    }
    if (answeredAt.present) {
      map['answered_at'] = Variable<DateTime>(answeredAt.value);
    }
    if (createdAt.present) {
      map['created_at'] = Variable<DateTime>(createdAt.value);
    }
    if (cachedAt.present) {
      map['cached_at'] = Variable<DateTime>(cachedAt.value);
    }
    if (rawJson.present) {
      map['raw_json'] = Variable<String>(rawJson.value);
    }
    if (rowid.present) {
      map['rowid'] = Variable<int>(rowid.value);
    }
    return map;
  }

  @override
  String toString() {
    return (StringBuffer('CachedApprovalsCompanion(')
          ..write('id: $id, ')
          ..write('accountId: $accountId, ')
          ..write('runId: $runId, ')
          ..write('toolCallId: $toolCallId, ')
          ..write('kind: $kind, ')
          ..write('summary: $summary, ')
          ..write('detailJson: $detailJson, ')
          ..write('status: $status, ')
          ..write('answer: $answer, ')
          ..write('answeredBy: $answeredBy, ')
          ..write('answeredAt: $answeredAt, ')
          ..write('createdAt: $createdAt, ')
          ..write('cachedAt: $cachedAt, ')
          ..write('rawJson: $rawJson, ')
          ..write('rowid: $rowid')
          ..write(')'))
        .toString();
  }
}

class $CachedEventCursorsTable extends CachedEventCursors
    with TableInfo<$CachedEventCursorsTable, CachedEventCursorRow> {
  @override
  final GeneratedDatabase attachedDatabase;
  final String? _alias;
  $CachedEventCursorsTable(this.attachedDatabase, [this._alias]);
  static const VerificationMeta _streamKeyMeta = const VerificationMeta(
    'streamKey',
  );
  @override
  late final GeneratedColumn<String> streamKey = GeneratedColumn<String>(
    'stream_key',
    aliasedName,
    false,
    type: DriftSqlType.string,
    requiredDuringInsert: true,
  );
  static const VerificationMeta _deviceIdMeta = const VerificationMeta(
    'deviceId',
  );
  @override
  late final GeneratedColumn<String> deviceId = GeneratedColumn<String>(
    'device_id',
    aliasedName,
    false,
    type: DriftSqlType.string,
    requiredDuringInsert: false,
    defaultValue: const Constant(''),
  );
  static const VerificationMeta _accountIdMeta = const VerificationMeta(
    'accountId',
  );
  @override
  late final GeneratedColumn<String> accountId = GeneratedColumn<String>(
    'account_id',
    aliasedName,
    false,
    type: DriftSqlType.string,
    requiredDuringInsert: false,
    defaultValue: const Constant(''),
  );
  static const VerificationMeta _lastSeqMeta = const VerificationMeta(
    'lastSeq',
  );
  @override
  late final GeneratedColumn<int> lastSeq = GeneratedColumn<int>(
    'last_seq',
    aliasedName,
    false,
    type: DriftSqlType.int,
    requiredDuringInsert: false,
    defaultValue: const Constant(0),
  );
  static const VerificationMeta _lastFenceMeta = const VerificationMeta(
    'lastFence',
  );
  @override
  late final GeneratedColumn<int> lastFence = GeneratedColumn<int>(
    'last_fence',
    aliasedName,
    false,
    type: DriftSqlType.int,
    requiredDuringInsert: false,
    defaultValue: const Constant(0),
  );
  static const VerificationMeta _updatedAtMeta = const VerificationMeta(
    'updatedAt',
  );
  @override
  late final GeneratedColumn<DateTime> updatedAt = GeneratedColumn<DateTime>(
    'updated_at',
    aliasedName,
    false,
    type: DriftSqlType.dateTime,
    requiredDuringInsert: true,
  );
  @override
  List<GeneratedColumn> get $columns => [
    streamKey,
    deviceId,
    accountId,
    lastSeq,
    lastFence,
    updatedAt,
  ];
  @override
  String get aliasedName => _alias ?? actualTableName;
  @override
  String get actualTableName => $name;
  static const String $name = 'cached_event_cursors';
  @override
  VerificationContext validateIntegrity(
    Insertable<CachedEventCursorRow> instance, {
    bool isInserting = false,
  }) {
    final context = VerificationContext();
    final data = instance.toColumns(true);
    if (data.containsKey('stream_key')) {
      context.handle(
        _streamKeyMeta,
        streamKey.isAcceptableOrUnknown(data['stream_key']!, _streamKeyMeta),
      );
    } else if (isInserting) {
      context.missing(_streamKeyMeta);
    }
    if (data.containsKey('device_id')) {
      context.handle(
        _deviceIdMeta,
        deviceId.isAcceptableOrUnknown(data['device_id']!, _deviceIdMeta),
      );
    }
    if (data.containsKey('account_id')) {
      context.handle(
        _accountIdMeta,
        accountId.isAcceptableOrUnknown(data['account_id']!, _accountIdMeta),
      );
    }
    if (data.containsKey('last_seq')) {
      context.handle(
        _lastSeqMeta,
        lastSeq.isAcceptableOrUnknown(data['last_seq']!, _lastSeqMeta),
      );
    }
    if (data.containsKey('last_fence')) {
      context.handle(
        _lastFenceMeta,
        lastFence.isAcceptableOrUnknown(data['last_fence']!, _lastFenceMeta),
      );
    }
    if (data.containsKey('updated_at')) {
      context.handle(
        _updatedAtMeta,
        updatedAt.isAcceptableOrUnknown(data['updated_at']!, _updatedAtMeta),
      );
    } else if (isInserting) {
      context.missing(_updatedAtMeta);
    }
    return context;
  }

  @override
  Set<GeneratedColumn> get $primaryKey => {streamKey, deviceId};
  @override
  CachedEventCursorRow map(Map<String, dynamic> data, {String? tablePrefix}) {
    final effectivePrefix = tablePrefix != null ? '$tablePrefix.' : '';
    return CachedEventCursorRow(
      streamKey: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}stream_key'],
      )!,
      deviceId: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}device_id'],
      )!,
      accountId: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}account_id'],
      )!,
      lastSeq: attachedDatabase.typeMapping.read(
        DriftSqlType.int,
        data['${effectivePrefix}last_seq'],
      )!,
      lastFence: attachedDatabase.typeMapping.read(
        DriftSqlType.int,
        data['${effectivePrefix}last_fence'],
      )!,
      updatedAt: attachedDatabase.typeMapping.read(
        DriftSqlType.dateTime,
        data['${effectivePrefix}updated_at'],
      )!,
    );
  }

  @override
  $CachedEventCursorsTable createAlias(String alias) {
    return $CachedEventCursorsTable(attachedDatabase, alias);
  }
}

class CachedEventCursorRow extends DataClass
    implements Insertable<CachedEventCursorRow> {
  final String streamKey;
  final String deviceId;
  final String accountId;
  final int lastSeq;
  final int lastFence;
  final DateTime updatedAt;
  const CachedEventCursorRow({
    required this.streamKey,
    required this.deviceId,
    required this.accountId,
    required this.lastSeq,
    required this.lastFence,
    required this.updatedAt,
  });
  @override
  Map<String, Expression> toColumns(bool nullToAbsent) {
    final map = <String, Expression>{};
    map['stream_key'] = Variable<String>(streamKey);
    map['device_id'] = Variable<String>(deviceId);
    map['account_id'] = Variable<String>(accountId);
    map['last_seq'] = Variable<int>(lastSeq);
    map['last_fence'] = Variable<int>(lastFence);
    map['updated_at'] = Variable<DateTime>(updatedAt);
    return map;
  }

  CachedEventCursorsCompanion toCompanion(bool nullToAbsent) {
    return CachedEventCursorsCompanion(
      streamKey: Value(streamKey),
      deviceId: Value(deviceId),
      accountId: Value(accountId),
      lastSeq: Value(lastSeq),
      lastFence: Value(lastFence),
      updatedAt: Value(updatedAt),
    );
  }

  factory CachedEventCursorRow.fromJson(
    Map<String, dynamic> json, {
    ValueSerializer? serializer,
  }) {
    serializer ??= driftRuntimeOptions.defaultSerializer;
    return CachedEventCursorRow(
      streamKey: serializer.fromJson<String>(json['streamKey']),
      deviceId: serializer.fromJson<String>(json['deviceId']),
      accountId: serializer.fromJson<String>(json['accountId']),
      lastSeq: serializer.fromJson<int>(json['lastSeq']),
      lastFence: serializer.fromJson<int>(json['lastFence']),
      updatedAt: serializer.fromJson<DateTime>(json['updatedAt']),
    );
  }
  @override
  Map<String, dynamic> toJson({ValueSerializer? serializer}) {
    serializer ??= driftRuntimeOptions.defaultSerializer;
    return <String, dynamic>{
      'streamKey': serializer.toJson<String>(streamKey),
      'deviceId': serializer.toJson<String>(deviceId),
      'accountId': serializer.toJson<String>(accountId),
      'lastSeq': serializer.toJson<int>(lastSeq),
      'lastFence': serializer.toJson<int>(lastFence),
      'updatedAt': serializer.toJson<DateTime>(updatedAt),
    };
  }

  CachedEventCursorRow copyWith({
    String? streamKey,
    String? deviceId,
    String? accountId,
    int? lastSeq,
    int? lastFence,
    DateTime? updatedAt,
  }) => CachedEventCursorRow(
    streamKey: streamKey ?? this.streamKey,
    deviceId: deviceId ?? this.deviceId,
    accountId: accountId ?? this.accountId,
    lastSeq: lastSeq ?? this.lastSeq,
    lastFence: lastFence ?? this.lastFence,
    updatedAt: updatedAt ?? this.updatedAt,
  );
  CachedEventCursorRow copyWithCompanion(CachedEventCursorsCompanion data) {
    return CachedEventCursorRow(
      streamKey: data.streamKey.present ? data.streamKey.value : this.streamKey,
      deviceId: data.deviceId.present ? data.deviceId.value : this.deviceId,
      accountId: data.accountId.present ? data.accountId.value : this.accountId,
      lastSeq: data.lastSeq.present ? data.lastSeq.value : this.lastSeq,
      lastFence: data.lastFence.present ? data.lastFence.value : this.lastFence,
      updatedAt: data.updatedAt.present ? data.updatedAt.value : this.updatedAt,
    );
  }

  @override
  String toString() {
    return (StringBuffer('CachedEventCursorRow(')
          ..write('streamKey: $streamKey, ')
          ..write('deviceId: $deviceId, ')
          ..write('accountId: $accountId, ')
          ..write('lastSeq: $lastSeq, ')
          ..write('lastFence: $lastFence, ')
          ..write('updatedAt: $updatedAt')
          ..write(')'))
        .toString();
  }

  @override
  int get hashCode => Object.hash(
    streamKey,
    deviceId,
    accountId,
    lastSeq,
    lastFence,
    updatedAt,
  );
  @override
  bool operator ==(Object other) =>
      identical(this, other) ||
      (other is CachedEventCursorRow &&
          other.streamKey == this.streamKey &&
          other.deviceId == this.deviceId &&
          other.accountId == this.accountId &&
          other.lastSeq == this.lastSeq &&
          other.lastFence == this.lastFence &&
          other.updatedAt == this.updatedAt);
}

class CachedEventCursorsCompanion
    extends UpdateCompanion<CachedEventCursorRow> {
  final Value<String> streamKey;
  final Value<String> deviceId;
  final Value<String> accountId;
  final Value<int> lastSeq;
  final Value<int> lastFence;
  final Value<DateTime> updatedAt;
  final Value<int> rowid;
  const CachedEventCursorsCompanion({
    this.streamKey = const Value.absent(),
    this.deviceId = const Value.absent(),
    this.accountId = const Value.absent(),
    this.lastSeq = const Value.absent(),
    this.lastFence = const Value.absent(),
    this.updatedAt = const Value.absent(),
    this.rowid = const Value.absent(),
  });
  CachedEventCursorsCompanion.insert({
    required String streamKey,
    this.deviceId = const Value.absent(),
    this.accountId = const Value.absent(),
    this.lastSeq = const Value.absent(),
    this.lastFence = const Value.absent(),
    required DateTime updatedAt,
    this.rowid = const Value.absent(),
  }) : streamKey = Value(streamKey),
       updatedAt = Value(updatedAt);
  static Insertable<CachedEventCursorRow> custom({
    Expression<String>? streamKey,
    Expression<String>? deviceId,
    Expression<String>? accountId,
    Expression<int>? lastSeq,
    Expression<int>? lastFence,
    Expression<DateTime>? updatedAt,
    Expression<int>? rowid,
  }) {
    return RawValuesInsertable({
      if (streamKey != null) 'stream_key': streamKey,
      if (deviceId != null) 'device_id': deviceId,
      if (accountId != null) 'account_id': accountId,
      if (lastSeq != null) 'last_seq': lastSeq,
      if (lastFence != null) 'last_fence': lastFence,
      if (updatedAt != null) 'updated_at': updatedAt,
      if (rowid != null) 'rowid': rowid,
    });
  }

  CachedEventCursorsCompanion copyWith({
    Value<String>? streamKey,
    Value<String>? deviceId,
    Value<String>? accountId,
    Value<int>? lastSeq,
    Value<int>? lastFence,
    Value<DateTime>? updatedAt,
    Value<int>? rowid,
  }) {
    return CachedEventCursorsCompanion(
      streamKey: streamKey ?? this.streamKey,
      deviceId: deviceId ?? this.deviceId,
      accountId: accountId ?? this.accountId,
      lastSeq: lastSeq ?? this.lastSeq,
      lastFence: lastFence ?? this.lastFence,
      updatedAt: updatedAt ?? this.updatedAt,
      rowid: rowid ?? this.rowid,
    );
  }

  @override
  Map<String, Expression> toColumns(bool nullToAbsent) {
    final map = <String, Expression>{};
    if (streamKey.present) {
      map['stream_key'] = Variable<String>(streamKey.value);
    }
    if (deviceId.present) {
      map['device_id'] = Variable<String>(deviceId.value);
    }
    if (accountId.present) {
      map['account_id'] = Variable<String>(accountId.value);
    }
    if (lastSeq.present) {
      map['last_seq'] = Variable<int>(lastSeq.value);
    }
    if (lastFence.present) {
      map['last_fence'] = Variable<int>(lastFence.value);
    }
    if (updatedAt.present) {
      map['updated_at'] = Variable<DateTime>(updatedAt.value);
    }
    if (rowid.present) {
      map['rowid'] = Variable<int>(rowid.value);
    }
    return map;
  }

  @override
  String toString() {
    return (StringBuffer('CachedEventCursorsCompanion(')
          ..write('streamKey: $streamKey, ')
          ..write('deviceId: $deviceId, ')
          ..write('accountId: $accountId, ')
          ..write('lastSeq: $lastSeq, ')
          ..write('lastFence: $lastFence, ')
          ..write('updatedAt: $updatedAt, ')
          ..write('rowid: $rowid')
          ..write(')'))
        .toString();
  }
}

class $CachedSyncMetaTable extends CachedSyncMeta
    with TableInfo<$CachedSyncMetaTable, CachedSyncMetaRow> {
  @override
  final GeneratedDatabase attachedDatabase;
  final String? _alias;
  $CachedSyncMetaTable(this.attachedDatabase, [this._alias]);
  static const VerificationMeta _accountIdMeta = const VerificationMeta(
    'accountId',
  );
  @override
  late final GeneratedColumn<String> accountId = GeneratedColumn<String>(
    'account_id',
    aliasedName,
    false,
    type: DriftSqlType.string,
    requiredDuringInsert: false,
    defaultValue: const Constant(''),
  );
  static const VerificationMeta _scopeKeyMeta = const VerificationMeta(
    'scopeKey',
  );
  @override
  late final GeneratedColumn<String> scopeKey = GeneratedColumn<String>(
    'scope_key',
    aliasedName,
    false,
    type: DriftSqlType.string,
    requiredDuringInsert: true,
  );
  static const VerificationMeta _lastSyncedAtMeta = const VerificationMeta(
    'lastSyncedAt',
  );
  @override
  late final GeneratedColumn<DateTime> lastSyncedAt = GeneratedColumn<DateTime>(
    'last_synced_at',
    aliasedName,
    false,
    type: DriftSqlType.dateTime,
    requiredDuringInsert: true,
  );
  static const VerificationMeta _nextCursorMeta = const VerificationMeta(
    'nextCursor',
  );
  @override
  late final GeneratedColumn<String> nextCursor = GeneratedColumn<String>(
    'next_cursor',
    aliasedName,
    true,
    type: DriftSqlType.string,
    requiredDuringInsert: false,
  );
  @override
  List<GeneratedColumn> get $columns => [
    accountId,
    scopeKey,
    lastSyncedAt,
    nextCursor,
  ];
  @override
  String get aliasedName => _alias ?? actualTableName;
  @override
  String get actualTableName => $name;
  static const String $name = 'cached_sync_meta';
  @override
  VerificationContext validateIntegrity(
    Insertable<CachedSyncMetaRow> instance, {
    bool isInserting = false,
  }) {
    final context = VerificationContext();
    final data = instance.toColumns(true);
    if (data.containsKey('account_id')) {
      context.handle(
        _accountIdMeta,
        accountId.isAcceptableOrUnknown(data['account_id']!, _accountIdMeta),
      );
    }
    if (data.containsKey('scope_key')) {
      context.handle(
        _scopeKeyMeta,
        scopeKey.isAcceptableOrUnknown(data['scope_key']!, _scopeKeyMeta),
      );
    } else if (isInserting) {
      context.missing(_scopeKeyMeta);
    }
    if (data.containsKey('last_synced_at')) {
      context.handle(
        _lastSyncedAtMeta,
        lastSyncedAt.isAcceptableOrUnknown(
          data['last_synced_at']!,
          _lastSyncedAtMeta,
        ),
      );
    } else if (isInserting) {
      context.missing(_lastSyncedAtMeta);
    }
    if (data.containsKey('next_cursor')) {
      context.handle(
        _nextCursorMeta,
        nextCursor.isAcceptableOrUnknown(data['next_cursor']!, _nextCursorMeta),
      );
    }
    return context;
  }

  @override
  Set<GeneratedColumn> get $primaryKey => {accountId, scopeKey};
  @override
  CachedSyncMetaRow map(Map<String, dynamic> data, {String? tablePrefix}) {
    final effectivePrefix = tablePrefix != null ? '$tablePrefix.' : '';
    return CachedSyncMetaRow(
      accountId: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}account_id'],
      )!,
      scopeKey: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}scope_key'],
      )!,
      lastSyncedAt: attachedDatabase.typeMapping.read(
        DriftSqlType.dateTime,
        data['${effectivePrefix}last_synced_at'],
      )!,
      nextCursor: attachedDatabase.typeMapping.read(
        DriftSqlType.string,
        data['${effectivePrefix}next_cursor'],
      ),
    );
  }

  @override
  $CachedSyncMetaTable createAlias(String alias) {
    return $CachedSyncMetaTable(attachedDatabase, alias);
  }
}

class CachedSyncMetaRow extends DataClass
    implements Insertable<CachedSyncMetaRow> {
  final String accountId;
  final String scopeKey;
  final DateTime lastSyncedAt;
  final String? nextCursor;
  const CachedSyncMetaRow({
    required this.accountId,
    required this.scopeKey,
    required this.lastSyncedAt,
    this.nextCursor,
  });
  @override
  Map<String, Expression> toColumns(bool nullToAbsent) {
    final map = <String, Expression>{};
    map['account_id'] = Variable<String>(accountId);
    map['scope_key'] = Variable<String>(scopeKey);
    map['last_synced_at'] = Variable<DateTime>(lastSyncedAt);
    if (!nullToAbsent || nextCursor != null) {
      map['next_cursor'] = Variable<String>(nextCursor);
    }
    return map;
  }

  CachedSyncMetaCompanion toCompanion(bool nullToAbsent) {
    return CachedSyncMetaCompanion(
      accountId: Value(accountId),
      scopeKey: Value(scopeKey),
      lastSyncedAt: Value(lastSyncedAt),
      nextCursor: nextCursor == null && nullToAbsent
          ? const Value.absent()
          : Value(nextCursor),
    );
  }

  factory CachedSyncMetaRow.fromJson(
    Map<String, dynamic> json, {
    ValueSerializer? serializer,
  }) {
    serializer ??= driftRuntimeOptions.defaultSerializer;
    return CachedSyncMetaRow(
      accountId: serializer.fromJson<String>(json['accountId']),
      scopeKey: serializer.fromJson<String>(json['scopeKey']),
      lastSyncedAt: serializer.fromJson<DateTime>(json['lastSyncedAt']),
      nextCursor: serializer.fromJson<String?>(json['nextCursor']),
    );
  }
  @override
  Map<String, dynamic> toJson({ValueSerializer? serializer}) {
    serializer ??= driftRuntimeOptions.defaultSerializer;
    return <String, dynamic>{
      'accountId': serializer.toJson<String>(accountId),
      'scopeKey': serializer.toJson<String>(scopeKey),
      'lastSyncedAt': serializer.toJson<DateTime>(lastSyncedAt),
      'nextCursor': serializer.toJson<String?>(nextCursor),
    };
  }

  CachedSyncMetaRow copyWith({
    String? accountId,
    String? scopeKey,
    DateTime? lastSyncedAt,
    Value<String?> nextCursor = const Value.absent(),
  }) => CachedSyncMetaRow(
    accountId: accountId ?? this.accountId,
    scopeKey: scopeKey ?? this.scopeKey,
    lastSyncedAt: lastSyncedAt ?? this.lastSyncedAt,
    nextCursor: nextCursor.present ? nextCursor.value : this.nextCursor,
  );
  CachedSyncMetaRow copyWithCompanion(CachedSyncMetaCompanion data) {
    return CachedSyncMetaRow(
      accountId: data.accountId.present ? data.accountId.value : this.accountId,
      scopeKey: data.scopeKey.present ? data.scopeKey.value : this.scopeKey,
      lastSyncedAt: data.lastSyncedAt.present
          ? data.lastSyncedAt.value
          : this.lastSyncedAt,
      nextCursor: data.nextCursor.present
          ? data.nextCursor.value
          : this.nextCursor,
    );
  }

  @override
  String toString() {
    return (StringBuffer('CachedSyncMetaRow(')
          ..write('accountId: $accountId, ')
          ..write('scopeKey: $scopeKey, ')
          ..write('lastSyncedAt: $lastSyncedAt, ')
          ..write('nextCursor: $nextCursor')
          ..write(')'))
        .toString();
  }

  @override
  int get hashCode =>
      Object.hash(accountId, scopeKey, lastSyncedAt, nextCursor);
  @override
  bool operator ==(Object other) =>
      identical(this, other) ||
      (other is CachedSyncMetaRow &&
          other.accountId == this.accountId &&
          other.scopeKey == this.scopeKey &&
          other.lastSyncedAt == this.lastSyncedAt &&
          other.nextCursor == this.nextCursor);
}

class CachedSyncMetaCompanion extends UpdateCompanion<CachedSyncMetaRow> {
  final Value<String> accountId;
  final Value<String> scopeKey;
  final Value<DateTime> lastSyncedAt;
  final Value<String?> nextCursor;
  final Value<int> rowid;
  const CachedSyncMetaCompanion({
    this.accountId = const Value.absent(),
    this.scopeKey = const Value.absent(),
    this.lastSyncedAt = const Value.absent(),
    this.nextCursor = const Value.absent(),
    this.rowid = const Value.absent(),
  });
  CachedSyncMetaCompanion.insert({
    this.accountId = const Value.absent(),
    required String scopeKey,
    required DateTime lastSyncedAt,
    this.nextCursor = const Value.absent(),
    this.rowid = const Value.absent(),
  }) : scopeKey = Value(scopeKey),
       lastSyncedAt = Value(lastSyncedAt);
  static Insertable<CachedSyncMetaRow> custom({
    Expression<String>? accountId,
    Expression<String>? scopeKey,
    Expression<DateTime>? lastSyncedAt,
    Expression<String>? nextCursor,
    Expression<int>? rowid,
  }) {
    return RawValuesInsertable({
      if (accountId != null) 'account_id': accountId,
      if (scopeKey != null) 'scope_key': scopeKey,
      if (lastSyncedAt != null) 'last_synced_at': lastSyncedAt,
      if (nextCursor != null) 'next_cursor': nextCursor,
      if (rowid != null) 'rowid': rowid,
    });
  }

  CachedSyncMetaCompanion copyWith({
    Value<String>? accountId,
    Value<String>? scopeKey,
    Value<DateTime>? lastSyncedAt,
    Value<String?>? nextCursor,
    Value<int>? rowid,
  }) {
    return CachedSyncMetaCompanion(
      accountId: accountId ?? this.accountId,
      scopeKey: scopeKey ?? this.scopeKey,
      lastSyncedAt: lastSyncedAt ?? this.lastSyncedAt,
      nextCursor: nextCursor ?? this.nextCursor,
      rowid: rowid ?? this.rowid,
    );
  }

  @override
  Map<String, Expression> toColumns(bool nullToAbsent) {
    final map = <String, Expression>{};
    if (accountId.present) {
      map['account_id'] = Variable<String>(accountId.value);
    }
    if (scopeKey.present) {
      map['scope_key'] = Variable<String>(scopeKey.value);
    }
    if (lastSyncedAt.present) {
      map['last_synced_at'] = Variable<DateTime>(lastSyncedAt.value);
    }
    if (nextCursor.present) {
      map['next_cursor'] = Variable<String>(nextCursor.value);
    }
    if (rowid.present) {
      map['rowid'] = Variable<int>(rowid.value);
    }
    return map;
  }

  @override
  String toString() {
    return (StringBuffer('CachedSyncMetaCompanion(')
          ..write('accountId: $accountId, ')
          ..write('scopeKey: $scopeKey, ')
          ..write('lastSyncedAt: $lastSyncedAt, ')
          ..write('nextCursor: $nextCursor, ')
          ..write('rowid: $rowid')
          ..write(')'))
        .toString();
  }
}

abstract class _$HugoCacheDb extends GeneratedDatabase {
  _$HugoCacheDb(QueryExecutor e) : super(e);
  $HugoCacheDbManager get managers => $HugoCacheDbManager(this);
  late final $CachedBotsTable cachedBots = $CachedBotsTable(this);
  late final $CachedConversationsTable cachedConversations =
      $CachedConversationsTable(this);
  late final $CachedMessagesTable cachedMessages = $CachedMessagesTable(this);
  late final $CachedApprovalsTable cachedApprovals = $CachedApprovalsTable(
    this,
  );
  late final $CachedEventCursorsTable cachedEventCursors =
      $CachedEventCursorsTable(this);
  late final $CachedSyncMetaTable cachedSyncMeta = $CachedSyncMetaTable(this);
  late final Index idxCachedBotsAccount = Index(
    'idx_cached_bots_account',
    'CREATE INDEX idx_cached_bots_account ON cached_bots (account_id)',
  );
  late final Index idxCachedConversationsAccountBot = Index(
    'idx_cached_conversations_account_bot',
    'CREATE INDEX idx_cached_conversations_account_bot ON cached_conversations (account_id, bot_id)',
  );
  late final Index idxCachedMessagesConv = Index(
    'idx_cached_messages_conv',
    'CREATE INDEX idx_cached_messages_conv ON cached_messages (account_id, conversation_id, created_at)',
  );
  late final Index idxCachedApprovalsAccountStatus = Index(
    'idx_cached_approvals_account_status',
    'CREATE INDEX idx_cached_approvals_account_status ON cached_approvals (account_id, status)',
  );
  late final Index idxCachedEventCursorsAccount = Index(
    'idx_cached_event_cursors_account',
    'CREATE INDEX idx_cached_event_cursors_account ON cached_event_cursors (account_id)',
  );
  @override
  Iterable<TableInfo<Table, Object?>> get allTables =>
      allSchemaEntities.whereType<TableInfo<Table, Object?>>();
  @override
  List<DatabaseSchemaEntity> get allSchemaEntities => [
    cachedBots,
    cachedConversations,
    cachedMessages,
    cachedApprovals,
    cachedEventCursors,
    cachedSyncMeta,
    idxCachedBotsAccount,
    idxCachedConversationsAccountBot,
    idxCachedMessagesConv,
    idxCachedApprovalsAccountStatus,
    idxCachedEventCursorsAccount,
  ];
}

typedef $$CachedBotsTableCreateCompanionBuilder = CachedBotsCompanion Function({
  required String id,
  Value<String> accountId,
  Value<String?> name,
  Value<String?> avatar,
  Value<String?> instructions,
  Value<String?> modelsJson,
  Value<String?> computerId,
  Value<String?> placement,
  Value<String?> approvalMode,
  Value<bool?> memoryOn,
  Value<int?> version,
  Value<bool> online,
  Value<String?> presenceState,
  Value<DateTime?> deletedAt,
  Value<DateTime?> createdAt,
  required DateTime cachedAt,
  required String rawJson,
  Value<int> rowid,
});
typedef $$CachedBotsTableUpdateCompanionBuilder = CachedBotsCompanion Function({
  Value<String> id,
  Value<String> accountId,
  Value<String?> name,
  Value<String?> avatar,
  Value<String?> instructions,
  Value<String?> modelsJson,
  Value<String?> computerId,
  Value<String?> placement,
  Value<String?> approvalMode,
  Value<bool?> memoryOn,
  Value<int?> version,
  Value<bool> online,
  Value<String?> presenceState,
  Value<DateTime?> deletedAt,
  Value<DateTime?> createdAt,
  Value<DateTime> cachedAt,
  Value<String> rawJson,
  Value<int> rowid,
});

class $$CachedBotsTableFilterComposer
    extends Composer<_$HugoCacheDb, $CachedBotsTable> {
  $$CachedBotsTableFilterComposer({
    required super.$db,
    required super.$table,
    super.joinBuilder,
    super.$addJoinBuilderToRootComposer,
    super.$removeJoinBuilderFromRootComposer,
  });
  ColumnFilters<String> get id => $composableBuilder(
    column: $table.id,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get accountId => $composableBuilder(
    column: $table.accountId,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get name => $composableBuilder(
    column: $table.name,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get avatar => $composableBuilder(
    column: $table.avatar,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get instructions => $composableBuilder(
    column: $table.instructions,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get modelsJson => $composableBuilder(
    column: $table.modelsJson,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get computerId => $composableBuilder(
    column: $table.computerId,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get placement => $composableBuilder(
    column: $table.placement,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get approvalMode => $composableBuilder(
    column: $table.approvalMode,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<bool> get memoryOn => $composableBuilder(
    column: $table.memoryOn,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<int> get version => $composableBuilder(
    column: $table.version,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<bool> get online => $composableBuilder(
    column: $table.online,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get presenceState => $composableBuilder(
    column: $table.presenceState,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<DateTime> get deletedAt => $composableBuilder(
    column: $table.deletedAt,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<DateTime> get createdAt => $composableBuilder(
    column: $table.createdAt,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<DateTime> get cachedAt => $composableBuilder(
    column: $table.cachedAt,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get rawJson => $composableBuilder(
    column: $table.rawJson,
    builder: (column) => ColumnFilters(column),
  );
}

class $$CachedBotsTableOrderingComposer
    extends Composer<_$HugoCacheDb, $CachedBotsTable> {
  $$CachedBotsTableOrderingComposer({
    required super.$db,
    required super.$table,
    super.joinBuilder,
    super.$addJoinBuilderToRootComposer,
    super.$removeJoinBuilderFromRootComposer,
  });
  ColumnOrderings<String> get id => $composableBuilder(
    column: $table.id,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get accountId => $composableBuilder(
    column: $table.accountId,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get name => $composableBuilder(
    column: $table.name,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get avatar => $composableBuilder(
    column: $table.avatar,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get instructions => $composableBuilder(
    column: $table.instructions,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get modelsJson => $composableBuilder(
    column: $table.modelsJson,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get computerId => $composableBuilder(
    column: $table.computerId,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get placement => $composableBuilder(
    column: $table.placement,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get approvalMode => $composableBuilder(
    column: $table.approvalMode,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<bool> get memoryOn => $composableBuilder(
    column: $table.memoryOn,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<int> get version => $composableBuilder(
    column: $table.version,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<bool> get online => $composableBuilder(
    column: $table.online,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get presenceState => $composableBuilder(
    column: $table.presenceState,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<DateTime> get deletedAt => $composableBuilder(
    column: $table.deletedAt,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<DateTime> get createdAt => $composableBuilder(
    column: $table.createdAt,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<DateTime> get cachedAt => $composableBuilder(
    column: $table.cachedAt,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get rawJson => $composableBuilder(
    column: $table.rawJson,
    builder: (column) => ColumnOrderings(column),
  );
}

class $$CachedBotsTableAnnotationComposer
    extends Composer<_$HugoCacheDb, $CachedBotsTable> {
  $$CachedBotsTableAnnotationComposer({
    required super.$db,
    required super.$table,
    super.joinBuilder,
    super.$addJoinBuilderToRootComposer,
    super.$removeJoinBuilderFromRootComposer,
  });
  GeneratedColumn<String> get id =>
      $composableBuilder(column: $table.id, builder: (column) => column);

  GeneratedColumn<String> get accountId =>
      $composableBuilder(column: $table.accountId, builder: (column) => column);

  GeneratedColumn<String> get name =>
      $composableBuilder(column: $table.name, builder: (column) => column);

  GeneratedColumn<String> get avatar =>
      $composableBuilder(column: $table.avatar, builder: (column) => column);

  GeneratedColumn<String> get instructions => $composableBuilder(
    column: $table.instructions,
    builder: (column) => column,
  );

  GeneratedColumn<String> get modelsJson => $composableBuilder(
    column: $table.modelsJson,
    builder: (column) => column,
  );

  GeneratedColumn<String> get computerId => $composableBuilder(
    column: $table.computerId,
    builder: (column) => column,
  );

  GeneratedColumn<String> get placement =>
      $composableBuilder(column: $table.placement, builder: (column) => column);

  GeneratedColumn<String> get approvalMode => $composableBuilder(
    column: $table.approvalMode,
    builder: (column) => column,
  );

  GeneratedColumn<bool> get memoryOn =>
      $composableBuilder(column: $table.memoryOn, builder: (column) => column);

  GeneratedColumn<int> get version =>
      $composableBuilder(column: $table.version, builder: (column) => column);

  GeneratedColumn<bool> get online =>
      $composableBuilder(column: $table.online, builder: (column) => column);

  GeneratedColumn<String> get presenceState => $composableBuilder(
    column: $table.presenceState,
    builder: (column) => column,
  );

  GeneratedColumn<DateTime> get deletedAt =>
      $composableBuilder(column: $table.deletedAt, builder: (column) => column);

  GeneratedColumn<DateTime> get createdAt =>
      $composableBuilder(column: $table.createdAt, builder: (column) => column);

  GeneratedColumn<DateTime> get cachedAt =>
      $composableBuilder(column: $table.cachedAt, builder: (column) => column);

  GeneratedColumn<String> get rawJson =>
      $composableBuilder(column: $table.rawJson, builder: (column) => column);
}

class $$CachedBotsTableTableManager
    extends
        RootTableManager<
          _$HugoCacheDb,
          $CachedBotsTable,
          CachedBotRow,
          $$CachedBotsTableFilterComposer,
          $$CachedBotsTableOrderingComposer,
          $$CachedBotsTableAnnotationComposer,
          $$CachedBotsTableCreateCompanionBuilder,
          $$CachedBotsTableUpdateCompanionBuilder,
          (
            CachedBotRow,
            BaseReferences<_$HugoCacheDb, $CachedBotsTable, CachedBotRow>,
          ),
          CachedBotRow,
          PrefetchHooks Function()
        > {
  $$CachedBotsTableTableManager(_$HugoCacheDb db, $CachedBotsTable table)
    : super(
        TableManagerState(
          db: db,
          table: table,
          createFilteringComposer: () =>
              $$CachedBotsTableFilterComposer($db: db, $table: table),
          createOrderingComposer: () =>
              $$CachedBotsTableOrderingComposer($db: db, $table: table),
          createComputedFieldComposer: () =>
              $$CachedBotsTableAnnotationComposer($db: db, $table: table),
          updateCompanionCallback:
              ({
                Value<String> id = const Value.absent(),
                Value<String> accountId = const Value.absent(),
                Value<String?> name = const Value.absent(),
                Value<String?> avatar = const Value.absent(),
                Value<String?> instructions = const Value.absent(),
                Value<String?> modelsJson = const Value.absent(),
                Value<String?> computerId = const Value.absent(),
                Value<String?> placement = const Value.absent(),
                Value<String?> approvalMode = const Value.absent(),
                Value<bool?> memoryOn = const Value.absent(),
                Value<int?> version = const Value.absent(),
                Value<bool> online = const Value.absent(),
                Value<String?> presenceState = const Value.absent(),
                Value<DateTime?> deletedAt = const Value.absent(),
                Value<DateTime?> createdAt = const Value.absent(),
                Value<DateTime> cachedAt = const Value.absent(),
                Value<String> rawJson = const Value.absent(),
                Value<int> rowid = const Value.absent(),
              }) => CachedBotsCompanion(
                id: id,
                accountId: accountId,
                name: name,
                avatar: avatar,
                instructions: instructions,
                modelsJson: modelsJson,
                computerId: computerId,
                placement: placement,
                approvalMode: approvalMode,
                memoryOn: memoryOn,
                version: version,
                online: online,
                presenceState: presenceState,
                deletedAt: deletedAt,
                createdAt: createdAt,
                cachedAt: cachedAt,
                rawJson: rawJson,
                rowid: rowid,
              ),
          createCompanionCallback:
              ({
                required String id,
                Value<String> accountId = const Value.absent(),
                Value<String?> name = const Value.absent(),
                Value<String?> avatar = const Value.absent(),
                Value<String?> instructions = const Value.absent(),
                Value<String?> modelsJson = const Value.absent(),
                Value<String?> computerId = const Value.absent(),
                Value<String?> placement = const Value.absent(),
                Value<String?> approvalMode = const Value.absent(),
                Value<bool?> memoryOn = const Value.absent(),
                Value<int?> version = const Value.absent(),
                Value<bool> online = const Value.absent(),
                Value<String?> presenceState = const Value.absent(),
                Value<DateTime?> deletedAt = const Value.absent(),
                Value<DateTime?> createdAt = const Value.absent(),
                required DateTime cachedAt,
                required String rawJson,
                Value<int> rowid = const Value.absent(),
              }) => CachedBotsCompanion.insert(
                id: id,
                accountId: accountId,
                name: name,
                avatar: avatar,
                instructions: instructions,
                modelsJson: modelsJson,
                computerId: computerId,
                placement: placement,
                approvalMode: approvalMode,
                memoryOn: memoryOn,
                version: version,
                online: online,
                presenceState: presenceState,
                deletedAt: deletedAt,
                createdAt: createdAt,
                cachedAt: cachedAt,
                rawJson: rawJson,
                rowid: rowid,
              ),
          withReferenceMapper: (p0) => p0
              .map(
                (e) => (
                  e.readTable<$CachedBotsTable, CachedBotRow>(table),
                  BaseReferences<_$HugoCacheDb, $CachedBotsTable, CachedBotRow>(
                    db,
                    table,
                    e,
                  ),
                ),
              )
              .toList(),
          prefetchHooksCallback: null,
        ),
      );
}

typedef $$CachedBotsTableProcessedTableManager =
    ProcessedTableManager<
      _$HugoCacheDb,
      $CachedBotsTable,
      CachedBotRow,
      $$CachedBotsTableFilterComposer,
      $$CachedBotsTableOrderingComposer,
      $$CachedBotsTableAnnotationComposer,
      $$CachedBotsTableCreateCompanionBuilder,
      $$CachedBotsTableUpdateCompanionBuilder,
      (
        CachedBotRow,
        BaseReferences<_$HugoCacheDb, $CachedBotsTable, CachedBotRow>,
      ),
      CachedBotRow,
      PrefetchHooks Function()
    >;
typedef $$CachedConversationsTableCreateCompanionBuilder =
    CachedConversationsCompanion Function({
      required String id,
      Value<String> accountId,
      Value<String?> botId,
      Value<String?> channelId,
      Value<String?> kind,
      Value<String?> title,
      Value<String?> parentId,
      Value<DateTime?> createdAt,
      Value<DateTime?> lastActivityAt,
      required DateTime cachedAt,
      required String rawJson,
      Value<int> rowid,
    });
typedef $$CachedConversationsTableUpdateCompanionBuilder =
    CachedConversationsCompanion Function({
      Value<String> id,
      Value<String> accountId,
      Value<String?> botId,
      Value<String?> channelId,
      Value<String?> kind,
      Value<String?> title,
      Value<String?> parentId,
      Value<DateTime?> createdAt,
      Value<DateTime?> lastActivityAt,
      Value<DateTime> cachedAt,
      Value<String> rawJson,
      Value<int> rowid,
    });

class $$CachedConversationsTableFilterComposer
    extends Composer<_$HugoCacheDb, $CachedConversationsTable> {
  $$CachedConversationsTableFilterComposer({
    required super.$db,
    required super.$table,
    super.joinBuilder,
    super.$addJoinBuilderToRootComposer,
    super.$removeJoinBuilderFromRootComposer,
  });
  ColumnFilters<String> get id => $composableBuilder(
    column: $table.id,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get accountId => $composableBuilder(
    column: $table.accountId,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get botId => $composableBuilder(
    column: $table.botId,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get channelId => $composableBuilder(
    column: $table.channelId,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get kind => $composableBuilder(
    column: $table.kind,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get title => $composableBuilder(
    column: $table.title,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get parentId => $composableBuilder(
    column: $table.parentId,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<DateTime> get createdAt => $composableBuilder(
    column: $table.createdAt,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<DateTime> get lastActivityAt => $composableBuilder(
    column: $table.lastActivityAt,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<DateTime> get cachedAt => $composableBuilder(
    column: $table.cachedAt,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get rawJson => $composableBuilder(
    column: $table.rawJson,
    builder: (column) => ColumnFilters(column),
  );
}

class $$CachedConversationsTableOrderingComposer
    extends Composer<_$HugoCacheDb, $CachedConversationsTable> {
  $$CachedConversationsTableOrderingComposer({
    required super.$db,
    required super.$table,
    super.joinBuilder,
    super.$addJoinBuilderToRootComposer,
    super.$removeJoinBuilderFromRootComposer,
  });
  ColumnOrderings<String> get id => $composableBuilder(
    column: $table.id,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get accountId => $composableBuilder(
    column: $table.accountId,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get botId => $composableBuilder(
    column: $table.botId,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get channelId => $composableBuilder(
    column: $table.channelId,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get kind => $composableBuilder(
    column: $table.kind,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get title => $composableBuilder(
    column: $table.title,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get parentId => $composableBuilder(
    column: $table.parentId,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<DateTime> get createdAt => $composableBuilder(
    column: $table.createdAt,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<DateTime> get lastActivityAt => $composableBuilder(
    column: $table.lastActivityAt,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<DateTime> get cachedAt => $composableBuilder(
    column: $table.cachedAt,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get rawJson => $composableBuilder(
    column: $table.rawJson,
    builder: (column) => ColumnOrderings(column),
  );
}

class $$CachedConversationsTableAnnotationComposer
    extends Composer<_$HugoCacheDb, $CachedConversationsTable> {
  $$CachedConversationsTableAnnotationComposer({
    required super.$db,
    required super.$table,
    super.joinBuilder,
    super.$addJoinBuilderToRootComposer,
    super.$removeJoinBuilderFromRootComposer,
  });
  GeneratedColumn<String> get id =>
      $composableBuilder(column: $table.id, builder: (column) => column);

  GeneratedColumn<String> get accountId =>
      $composableBuilder(column: $table.accountId, builder: (column) => column);

  GeneratedColumn<String> get botId =>
      $composableBuilder(column: $table.botId, builder: (column) => column);

  GeneratedColumn<String> get channelId =>
      $composableBuilder(column: $table.channelId, builder: (column) => column);

  GeneratedColumn<String> get kind =>
      $composableBuilder(column: $table.kind, builder: (column) => column);

  GeneratedColumn<String> get title =>
      $composableBuilder(column: $table.title, builder: (column) => column);

  GeneratedColumn<String> get parentId =>
      $composableBuilder(column: $table.parentId, builder: (column) => column);

  GeneratedColumn<DateTime> get createdAt =>
      $composableBuilder(column: $table.createdAt, builder: (column) => column);

  GeneratedColumn<DateTime> get lastActivityAt => $composableBuilder(
    column: $table.lastActivityAt,
    builder: (column) => column,
  );

  GeneratedColumn<DateTime> get cachedAt =>
      $composableBuilder(column: $table.cachedAt, builder: (column) => column);

  GeneratedColumn<String> get rawJson =>
      $composableBuilder(column: $table.rawJson, builder: (column) => column);
}

class $$CachedConversationsTableTableManager
    extends
        RootTableManager<
          _$HugoCacheDb,
          $CachedConversationsTable,
          CachedConversationRow,
          $$CachedConversationsTableFilterComposer,
          $$CachedConversationsTableOrderingComposer,
          $$CachedConversationsTableAnnotationComposer,
          $$CachedConversationsTableCreateCompanionBuilder,
          $$CachedConversationsTableUpdateCompanionBuilder,
          (
            CachedConversationRow,
            BaseReferences<
              _$HugoCacheDb,
              $CachedConversationsTable,
              CachedConversationRow
            >,
          ),
          CachedConversationRow,
          PrefetchHooks Function()
        > {
  $$CachedConversationsTableTableManager(
    _$HugoCacheDb db,
    $CachedConversationsTable table,
  ) : super(
        TableManagerState(
          db: db,
          table: table,
          createFilteringComposer: () =>
              $$CachedConversationsTableFilterComposer($db: db, $table: table),
          createOrderingComposer: () =>
              $$CachedConversationsTableOrderingComposer(
                $db: db,
                $table: table,
              ),
          createComputedFieldComposer: () =>
              $$CachedConversationsTableAnnotationComposer(
                $db: db,
                $table: table,
              ),
          updateCompanionCallback:
              ({
                Value<String> id = const Value.absent(),
                Value<String> accountId = const Value.absent(),
                Value<String?> botId = const Value.absent(),
                Value<String?> channelId = const Value.absent(),
                Value<String?> kind = const Value.absent(),
                Value<String?> title = const Value.absent(),
                Value<String?> parentId = const Value.absent(),
                Value<DateTime?> createdAt = const Value.absent(),
                Value<DateTime?> lastActivityAt = const Value.absent(),
                Value<DateTime> cachedAt = const Value.absent(),
                Value<String> rawJson = const Value.absent(),
                Value<int> rowid = const Value.absent(),
              }) => CachedConversationsCompanion(
                id: id,
                accountId: accountId,
                botId: botId,
                channelId: channelId,
                kind: kind,
                title: title,
                parentId: parentId,
                createdAt: createdAt,
                lastActivityAt: lastActivityAt,
                cachedAt: cachedAt,
                rawJson: rawJson,
                rowid: rowid,
              ),
          createCompanionCallback:
              ({
                required String id,
                Value<String> accountId = const Value.absent(),
                Value<String?> botId = const Value.absent(),
                Value<String?> channelId = const Value.absent(),
                Value<String?> kind = const Value.absent(),
                Value<String?> title = const Value.absent(),
                Value<String?> parentId = const Value.absent(),
                Value<DateTime?> createdAt = const Value.absent(),
                Value<DateTime?> lastActivityAt = const Value.absent(),
                required DateTime cachedAt,
                required String rawJson,
                Value<int> rowid = const Value.absent(),
              }) => CachedConversationsCompanion.insert(
                id: id,
                accountId: accountId,
                botId: botId,
                channelId: channelId,
                kind: kind,
                title: title,
                parentId: parentId,
                createdAt: createdAt,
                lastActivityAt: lastActivityAt,
                cachedAt: cachedAt,
                rawJson: rawJson,
                rowid: rowid,
              ),
          withReferenceMapper: (p0) => p0
              .map(
                (e) => (
                  e.readTable<$CachedConversationsTable, CachedConversationRow>(
                    table,
                  ),
                  BaseReferences<
                    _$HugoCacheDb,
                    $CachedConversationsTable,
                    CachedConversationRow
                  >(db, table, e),
                ),
              )
              .toList(),
          prefetchHooksCallback: null,
        ),
      );
}

typedef $$CachedConversationsTableProcessedTableManager =
    ProcessedTableManager<
      _$HugoCacheDb,
      $CachedConversationsTable,
      CachedConversationRow,
      $$CachedConversationsTableFilterComposer,
      $$CachedConversationsTableOrderingComposer,
      $$CachedConversationsTableAnnotationComposer,
      $$CachedConversationsTableCreateCompanionBuilder,
      $$CachedConversationsTableUpdateCompanionBuilder,
      (
        CachedConversationRow,
        BaseReferences<
          _$HugoCacheDb,
          $CachedConversationsTable,
          CachedConversationRow
        >,
      ),
      CachedConversationRow,
      PrefetchHooks Function()
    >;
typedef $$CachedMessagesTableCreateCompanionBuilder =
    CachedMessagesCompanion Function({
      required String id,
      Value<String> accountId,
      required String conversationId,
      required String role,
      required String blocksJson,
      Value<String?> runId,
      Value<int?> seq,
      required DateTime createdAt,
      required DateTime cachedAt,
      Value<int> rowid,
    });
typedef $$CachedMessagesTableUpdateCompanionBuilder =
    CachedMessagesCompanion Function({
      Value<String> id,
      Value<String> accountId,
      Value<String> conversationId,
      Value<String> role,
      Value<String> blocksJson,
      Value<String?> runId,
      Value<int?> seq,
      Value<DateTime> createdAt,
      Value<DateTime> cachedAt,
      Value<int> rowid,
    });

class $$CachedMessagesTableFilterComposer
    extends Composer<_$HugoCacheDb, $CachedMessagesTable> {
  $$CachedMessagesTableFilterComposer({
    required super.$db,
    required super.$table,
    super.joinBuilder,
    super.$addJoinBuilderToRootComposer,
    super.$removeJoinBuilderFromRootComposer,
  });
  ColumnFilters<String> get id => $composableBuilder(
    column: $table.id,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get accountId => $composableBuilder(
    column: $table.accountId,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get conversationId => $composableBuilder(
    column: $table.conversationId,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get role => $composableBuilder(
    column: $table.role,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get blocksJson => $composableBuilder(
    column: $table.blocksJson,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get runId => $composableBuilder(
    column: $table.runId,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<int> get seq => $composableBuilder(
    column: $table.seq,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<DateTime> get createdAt => $composableBuilder(
    column: $table.createdAt,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<DateTime> get cachedAt => $composableBuilder(
    column: $table.cachedAt,
    builder: (column) => ColumnFilters(column),
  );
}

class $$CachedMessagesTableOrderingComposer
    extends Composer<_$HugoCacheDb, $CachedMessagesTable> {
  $$CachedMessagesTableOrderingComposer({
    required super.$db,
    required super.$table,
    super.joinBuilder,
    super.$addJoinBuilderToRootComposer,
    super.$removeJoinBuilderFromRootComposer,
  });
  ColumnOrderings<String> get id => $composableBuilder(
    column: $table.id,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get accountId => $composableBuilder(
    column: $table.accountId,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get conversationId => $composableBuilder(
    column: $table.conversationId,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get role => $composableBuilder(
    column: $table.role,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get blocksJson => $composableBuilder(
    column: $table.blocksJson,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get runId => $composableBuilder(
    column: $table.runId,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<int> get seq => $composableBuilder(
    column: $table.seq,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<DateTime> get createdAt => $composableBuilder(
    column: $table.createdAt,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<DateTime> get cachedAt => $composableBuilder(
    column: $table.cachedAt,
    builder: (column) => ColumnOrderings(column),
  );
}

class $$CachedMessagesTableAnnotationComposer
    extends Composer<_$HugoCacheDb, $CachedMessagesTable> {
  $$CachedMessagesTableAnnotationComposer({
    required super.$db,
    required super.$table,
    super.joinBuilder,
    super.$addJoinBuilderToRootComposer,
    super.$removeJoinBuilderFromRootComposer,
  });
  GeneratedColumn<String> get id =>
      $composableBuilder(column: $table.id, builder: (column) => column);

  GeneratedColumn<String> get accountId =>
      $composableBuilder(column: $table.accountId, builder: (column) => column);

  GeneratedColumn<String> get conversationId => $composableBuilder(
    column: $table.conversationId,
    builder: (column) => column,
  );

  GeneratedColumn<String> get role =>
      $composableBuilder(column: $table.role, builder: (column) => column);

  GeneratedColumn<String> get blocksJson => $composableBuilder(
    column: $table.blocksJson,
    builder: (column) => column,
  );

  GeneratedColumn<String> get runId =>
      $composableBuilder(column: $table.runId, builder: (column) => column);

  GeneratedColumn<int> get seq =>
      $composableBuilder(column: $table.seq, builder: (column) => column);

  GeneratedColumn<DateTime> get createdAt =>
      $composableBuilder(column: $table.createdAt, builder: (column) => column);

  GeneratedColumn<DateTime> get cachedAt =>
      $composableBuilder(column: $table.cachedAt, builder: (column) => column);
}

class $$CachedMessagesTableTableManager
    extends
        RootTableManager<
          _$HugoCacheDb,
          $CachedMessagesTable,
          CachedMessageRow,
          $$CachedMessagesTableFilterComposer,
          $$CachedMessagesTableOrderingComposer,
          $$CachedMessagesTableAnnotationComposer,
          $$CachedMessagesTableCreateCompanionBuilder,
          $$CachedMessagesTableUpdateCompanionBuilder,
          (
            CachedMessageRow,
            BaseReferences<
              _$HugoCacheDb,
              $CachedMessagesTable,
              CachedMessageRow
            >,
          ),
          CachedMessageRow,
          PrefetchHooks Function()
        > {
  $$CachedMessagesTableTableManager(
    _$HugoCacheDb db,
    $CachedMessagesTable table,
  ) : super(
        TableManagerState(
          db: db,
          table: table,
          createFilteringComposer: () =>
              $$CachedMessagesTableFilterComposer($db: db, $table: table),
          createOrderingComposer: () =>
              $$CachedMessagesTableOrderingComposer($db: db, $table: table),
          createComputedFieldComposer: () =>
              $$CachedMessagesTableAnnotationComposer($db: db, $table: table),
          updateCompanionCallback:
              ({
                Value<String> id = const Value.absent(),
                Value<String> accountId = const Value.absent(),
                Value<String> conversationId = const Value.absent(),
                Value<String> role = const Value.absent(),
                Value<String> blocksJson = const Value.absent(),
                Value<String?> runId = const Value.absent(),
                Value<int?> seq = const Value.absent(),
                Value<DateTime> createdAt = const Value.absent(),
                Value<DateTime> cachedAt = const Value.absent(),
                Value<int> rowid = const Value.absent(),
              }) => CachedMessagesCompanion(
                id: id,
                accountId: accountId,
                conversationId: conversationId,
                role: role,
                blocksJson: blocksJson,
                runId: runId,
                seq: seq,
                createdAt: createdAt,
                cachedAt: cachedAt,
                rowid: rowid,
              ),
          createCompanionCallback:
              ({
                required String id,
                Value<String> accountId = const Value.absent(),
                required String conversationId,
                required String role,
                required String blocksJson,
                Value<String?> runId = const Value.absent(),
                Value<int?> seq = const Value.absent(),
                required DateTime createdAt,
                required DateTime cachedAt,
                Value<int> rowid = const Value.absent(),
              }) => CachedMessagesCompanion.insert(
                id: id,
                accountId: accountId,
                conversationId: conversationId,
                role: role,
                blocksJson: blocksJson,
                runId: runId,
                seq: seq,
                createdAt: createdAt,
                cachedAt: cachedAt,
                rowid: rowid,
              ),
          withReferenceMapper: (p0) => p0
              .map(
                (e) => (
                  e.readTable<$CachedMessagesTable, CachedMessageRow>(table),
                  BaseReferences<
                    _$HugoCacheDb,
                    $CachedMessagesTable,
                    CachedMessageRow
                  >(db, table, e),
                ),
              )
              .toList(),
          prefetchHooksCallback: null,
        ),
      );
}

typedef $$CachedMessagesTableProcessedTableManager =
    ProcessedTableManager<
      _$HugoCacheDb,
      $CachedMessagesTable,
      CachedMessageRow,
      $$CachedMessagesTableFilterComposer,
      $$CachedMessagesTableOrderingComposer,
      $$CachedMessagesTableAnnotationComposer,
      $$CachedMessagesTableCreateCompanionBuilder,
      $$CachedMessagesTableUpdateCompanionBuilder,
      (
        CachedMessageRow,
        BaseReferences<_$HugoCacheDb, $CachedMessagesTable, CachedMessageRow>,
      ),
      CachedMessageRow,
      PrefetchHooks Function()
    >;
typedef $$CachedApprovalsTableCreateCompanionBuilder =
    CachedApprovalsCompanion Function({
      required String id,
      Value<String> accountId,
      Value<String?> runId,
      Value<String?> toolCallId,
      Value<String?> kind,
      Value<String?> summary,
      Value<String?> detailJson,
      Value<String?> status,
      Value<String?> answer,
      Value<String?> answeredBy,
      Value<DateTime?> answeredAt,
      Value<DateTime?> createdAt,
      required DateTime cachedAt,
      required String rawJson,
      Value<int> rowid,
    });
typedef $$CachedApprovalsTableUpdateCompanionBuilder =
    CachedApprovalsCompanion Function({
      Value<String> id,
      Value<String> accountId,
      Value<String?> runId,
      Value<String?> toolCallId,
      Value<String?> kind,
      Value<String?> summary,
      Value<String?> detailJson,
      Value<String?> status,
      Value<String?> answer,
      Value<String?> answeredBy,
      Value<DateTime?> answeredAt,
      Value<DateTime?> createdAt,
      Value<DateTime> cachedAt,
      Value<String> rawJson,
      Value<int> rowid,
    });

class $$CachedApprovalsTableFilterComposer
    extends Composer<_$HugoCacheDb, $CachedApprovalsTable> {
  $$CachedApprovalsTableFilterComposer({
    required super.$db,
    required super.$table,
    super.joinBuilder,
    super.$addJoinBuilderToRootComposer,
    super.$removeJoinBuilderFromRootComposer,
  });
  ColumnFilters<String> get id => $composableBuilder(
    column: $table.id,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get accountId => $composableBuilder(
    column: $table.accountId,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get runId => $composableBuilder(
    column: $table.runId,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get toolCallId => $composableBuilder(
    column: $table.toolCallId,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get kind => $composableBuilder(
    column: $table.kind,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get summary => $composableBuilder(
    column: $table.summary,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get detailJson => $composableBuilder(
    column: $table.detailJson,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get status => $composableBuilder(
    column: $table.status,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get answer => $composableBuilder(
    column: $table.answer,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get answeredBy => $composableBuilder(
    column: $table.answeredBy,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<DateTime> get answeredAt => $composableBuilder(
    column: $table.answeredAt,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<DateTime> get createdAt => $composableBuilder(
    column: $table.createdAt,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<DateTime> get cachedAt => $composableBuilder(
    column: $table.cachedAt,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get rawJson => $composableBuilder(
    column: $table.rawJson,
    builder: (column) => ColumnFilters(column),
  );
}

class $$CachedApprovalsTableOrderingComposer
    extends Composer<_$HugoCacheDb, $CachedApprovalsTable> {
  $$CachedApprovalsTableOrderingComposer({
    required super.$db,
    required super.$table,
    super.joinBuilder,
    super.$addJoinBuilderToRootComposer,
    super.$removeJoinBuilderFromRootComposer,
  });
  ColumnOrderings<String> get id => $composableBuilder(
    column: $table.id,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get accountId => $composableBuilder(
    column: $table.accountId,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get runId => $composableBuilder(
    column: $table.runId,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get toolCallId => $composableBuilder(
    column: $table.toolCallId,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get kind => $composableBuilder(
    column: $table.kind,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get summary => $composableBuilder(
    column: $table.summary,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get detailJson => $composableBuilder(
    column: $table.detailJson,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get status => $composableBuilder(
    column: $table.status,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get answer => $composableBuilder(
    column: $table.answer,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get answeredBy => $composableBuilder(
    column: $table.answeredBy,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<DateTime> get answeredAt => $composableBuilder(
    column: $table.answeredAt,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<DateTime> get createdAt => $composableBuilder(
    column: $table.createdAt,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<DateTime> get cachedAt => $composableBuilder(
    column: $table.cachedAt,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get rawJson => $composableBuilder(
    column: $table.rawJson,
    builder: (column) => ColumnOrderings(column),
  );
}

class $$CachedApprovalsTableAnnotationComposer
    extends Composer<_$HugoCacheDb, $CachedApprovalsTable> {
  $$CachedApprovalsTableAnnotationComposer({
    required super.$db,
    required super.$table,
    super.joinBuilder,
    super.$addJoinBuilderToRootComposer,
    super.$removeJoinBuilderFromRootComposer,
  });
  GeneratedColumn<String> get id =>
      $composableBuilder(column: $table.id, builder: (column) => column);

  GeneratedColumn<String> get accountId =>
      $composableBuilder(column: $table.accountId, builder: (column) => column);

  GeneratedColumn<String> get runId =>
      $composableBuilder(column: $table.runId, builder: (column) => column);

  GeneratedColumn<String> get toolCallId => $composableBuilder(
    column: $table.toolCallId,
    builder: (column) => column,
  );

  GeneratedColumn<String> get kind =>
      $composableBuilder(column: $table.kind, builder: (column) => column);

  GeneratedColumn<String> get summary =>
      $composableBuilder(column: $table.summary, builder: (column) => column);

  GeneratedColumn<String> get detailJson => $composableBuilder(
    column: $table.detailJson,
    builder: (column) => column,
  );

  GeneratedColumn<String> get status =>
      $composableBuilder(column: $table.status, builder: (column) => column);

  GeneratedColumn<String> get answer =>
      $composableBuilder(column: $table.answer, builder: (column) => column);

  GeneratedColumn<String> get answeredBy => $composableBuilder(
    column: $table.answeredBy,
    builder: (column) => column,
  );

  GeneratedColumn<DateTime> get answeredAt => $composableBuilder(
    column: $table.answeredAt,
    builder: (column) => column,
  );

  GeneratedColumn<DateTime> get createdAt =>
      $composableBuilder(column: $table.createdAt, builder: (column) => column);

  GeneratedColumn<DateTime> get cachedAt =>
      $composableBuilder(column: $table.cachedAt, builder: (column) => column);

  GeneratedColumn<String> get rawJson =>
      $composableBuilder(column: $table.rawJson, builder: (column) => column);
}

class $$CachedApprovalsTableTableManager
    extends
        RootTableManager<
          _$HugoCacheDb,
          $CachedApprovalsTable,
          CachedApprovalRow,
          $$CachedApprovalsTableFilterComposer,
          $$CachedApprovalsTableOrderingComposer,
          $$CachedApprovalsTableAnnotationComposer,
          $$CachedApprovalsTableCreateCompanionBuilder,
          $$CachedApprovalsTableUpdateCompanionBuilder,
          (
            CachedApprovalRow,
            BaseReferences<
              _$HugoCacheDb,
              $CachedApprovalsTable,
              CachedApprovalRow
            >,
          ),
          CachedApprovalRow,
          PrefetchHooks Function()
        > {
  $$CachedApprovalsTableTableManager(
    _$HugoCacheDb db,
    $CachedApprovalsTable table,
  ) : super(
        TableManagerState(
          db: db,
          table: table,
          createFilteringComposer: () =>
              $$CachedApprovalsTableFilterComposer($db: db, $table: table),
          createOrderingComposer: () =>
              $$CachedApprovalsTableOrderingComposer($db: db, $table: table),
          createComputedFieldComposer: () =>
              $$CachedApprovalsTableAnnotationComposer($db: db, $table: table),
          updateCompanionCallback:
              ({
                Value<String> id = const Value.absent(),
                Value<String> accountId = const Value.absent(),
                Value<String?> runId = const Value.absent(),
                Value<String?> toolCallId = const Value.absent(),
                Value<String?> kind = const Value.absent(),
                Value<String?> summary = const Value.absent(),
                Value<String?> detailJson = const Value.absent(),
                Value<String?> status = const Value.absent(),
                Value<String?> answer = const Value.absent(),
                Value<String?> answeredBy = const Value.absent(),
                Value<DateTime?> answeredAt = const Value.absent(),
                Value<DateTime?> createdAt = const Value.absent(),
                Value<DateTime> cachedAt = const Value.absent(),
                Value<String> rawJson = const Value.absent(),
                Value<int> rowid = const Value.absent(),
              }) => CachedApprovalsCompanion(
                id: id,
                accountId: accountId,
                runId: runId,
                toolCallId: toolCallId,
                kind: kind,
                summary: summary,
                detailJson: detailJson,
                status: status,
                answer: answer,
                answeredBy: answeredBy,
                answeredAt: answeredAt,
                createdAt: createdAt,
                cachedAt: cachedAt,
                rawJson: rawJson,
                rowid: rowid,
              ),
          createCompanionCallback:
              ({
                required String id,
                Value<String> accountId = const Value.absent(),
                Value<String?> runId = const Value.absent(),
                Value<String?> toolCallId = const Value.absent(),
                Value<String?> kind = const Value.absent(),
                Value<String?> summary = const Value.absent(),
                Value<String?> detailJson = const Value.absent(),
                Value<String?> status = const Value.absent(),
                Value<String?> answer = const Value.absent(),
                Value<String?> answeredBy = const Value.absent(),
                Value<DateTime?> answeredAt = const Value.absent(),
                Value<DateTime?> createdAt = const Value.absent(),
                required DateTime cachedAt,
                required String rawJson,
                Value<int> rowid = const Value.absent(),
              }) => CachedApprovalsCompanion.insert(
                id: id,
                accountId: accountId,
                runId: runId,
                toolCallId: toolCallId,
                kind: kind,
                summary: summary,
                detailJson: detailJson,
                status: status,
                answer: answer,
                answeredBy: answeredBy,
                answeredAt: answeredAt,
                createdAt: createdAt,
                cachedAt: cachedAt,
                rawJson: rawJson,
                rowid: rowid,
              ),
          withReferenceMapper: (p0) => p0
              .map(
                (e) => (
                  e.readTable<$CachedApprovalsTable, CachedApprovalRow>(table),
                  BaseReferences<
                    _$HugoCacheDb,
                    $CachedApprovalsTable,
                    CachedApprovalRow
                  >(db, table, e),
                ),
              )
              .toList(),
          prefetchHooksCallback: null,
        ),
      );
}

typedef $$CachedApprovalsTableProcessedTableManager =
    ProcessedTableManager<
      _$HugoCacheDb,
      $CachedApprovalsTable,
      CachedApprovalRow,
      $$CachedApprovalsTableFilterComposer,
      $$CachedApprovalsTableOrderingComposer,
      $$CachedApprovalsTableAnnotationComposer,
      $$CachedApprovalsTableCreateCompanionBuilder,
      $$CachedApprovalsTableUpdateCompanionBuilder,
      (
        CachedApprovalRow,
        BaseReferences<_$HugoCacheDb, $CachedApprovalsTable, CachedApprovalRow>,
      ),
      CachedApprovalRow,
      PrefetchHooks Function()
    >;
typedef $$CachedEventCursorsTableCreateCompanionBuilder =
    CachedEventCursorsCompanion Function({
      required String streamKey,
      Value<String> deviceId,
      Value<String> accountId,
      Value<int> lastSeq,
      Value<int> lastFence,
      required DateTime updatedAt,
      Value<int> rowid,
    });
typedef $$CachedEventCursorsTableUpdateCompanionBuilder =
    CachedEventCursorsCompanion Function({
      Value<String> streamKey,
      Value<String> deviceId,
      Value<String> accountId,
      Value<int> lastSeq,
      Value<int> lastFence,
      Value<DateTime> updatedAt,
      Value<int> rowid,
    });

class $$CachedEventCursorsTableFilterComposer
    extends Composer<_$HugoCacheDb, $CachedEventCursorsTable> {
  $$CachedEventCursorsTableFilterComposer({
    required super.$db,
    required super.$table,
    super.joinBuilder,
    super.$addJoinBuilderToRootComposer,
    super.$removeJoinBuilderFromRootComposer,
  });
  ColumnFilters<String> get streamKey => $composableBuilder(
    column: $table.streamKey,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get deviceId => $composableBuilder(
    column: $table.deviceId,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get accountId => $composableBuilder(
    column: $table.accountId,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<int> get lastSeq => $composableBuilder(
    column: $table.lastSeq,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<int> get lastFence => $composableBuilder(
    column: $table.lastFence,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<DateTime> get updatedAt => $composableBuilder(
    column: $table.updatedAt,
    builder: (column) => ColumnFilters(column),
  );
}

class $$CachedEventCursorsTableOrderingComposer
    extends Composer<_$HugoCacheDb, $CachedEventCursorsTable> {
  $$CachedEventCursorsTableOrderingComposer({
    required super.$db,
    required super.$table,
    super.joinBuilder,
    super.$addJoinBuilderToRootComposer,
    super.$removeJoinBuilderFromRootComposer,
  });
  ColumnOrderings<String> get streamKey => $composableBuilder(
    column: $table.streamKey,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get deviceId => $composableBuilder(
    column: $table.deviceId,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get accountId => $composableBuilder(
    column: $table.accountId,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<int> get lastSeq => $composableBuilder(
    column: $table.lastSeq,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<int> get lastFence => $composableBuilder(
    column: $table.lastFence,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<DateTime> get updatedAt => $composableBuilder(
    column: $table.updatedAt,
    builder: (column) => ColumnOrderings(column),
  );
}

class $$CachedEventCursorsTableAnnotationComposer
    extends Composer<_$HugoCacheDb, $CachedEventCursorsTable> {
  $$CachedEventCursorsTableAnnotationComposer({
    required super.$db,
    required super.$table,
    super.joinBuilder,
    super.$addJoinBuilderToRootComposer,
    super.$removeJoinBuilderFromRootComposer,
  });
  GeneratedColumn<String> get streamKey =>
      $composableBuilder(column: $table.streamKey, builder: (column) => column);

  GeneratedColumn<String> get deviceId =>
      $composableBuilder(column: $table.deviceId, builder: (column) => column);

  GeneratedColumn<String> get accountId =>
      $composableBuilder(column: $table.accountId, builder: (column) => column);

  GeneratedColumn<int> get lastSeq =>
      $composableBuilder(column: $table.lastSeq, builder: (column) => column);

  GeneratedColumn<int> get lastFence =>
      $composableBuilder(column: $table.lastFence, builder: (column) => column);

  GeneratedColumn<DateTime> get updatedAt =>
      $composableBuilder(column: $table.updatedAt, builder: (column) => column);
}

class $$CachedEventCursorsTableTableManager
    extends
        RootTableManager<
          _$HugoCacheDb,
          $CachedEventCursorsTable,
          CachedEventCursorRow,
          $$CachedEventCursorsTableFilterComposer,
          $$CachedEventCursorsTableOrderingComposer,
          $$CachedEventCursorsTableAnnotationComposer,
          $$CachedEventCursorsTableCreateCompanionBuilder,
          $$CachedEventCursorsTableUpdateCompanionBuilder,
          (
            CachedEventCursorRow,
            BaseReferences<
              _$HugoCacheDb,
              $CachedEventCursorsTable,
              CachedEventCursorRow
            >,
          ),
          CachedEventCursorRow,
          PrefetchHooks Function()
        > {
  $$CachedEventCursorsTableTableManager(
    _$HugoCacheDb db,
    $CachedEventCursorsTable table,
  ) : super(
        TableManagerState(
          db: db,
          table: table,
          createFilteringComposer: () =>
              $$CachedEventCursorsTableFilterComposer($db: db, $table: table),
          createOrderingComposer: () =>
              $$CachedEventCursorsTableOrderingComposer($db: db, $table: table),
          createComputedFieldComposer: () =>
              $$CachedEventCursorsTableAnnotationComposer(
                $db: db,
                $table: table,
              ),
          updateCompanionCallback:
              ({
                Value<String> streamKey = const Value.absent(),
                Value<String> deviceId = const Value.absent(),
                Value<String> accountId = const Value.absent(),
                Value<int> lastSeq = const Value.absent(),
                Value<int> lastFence = const Value.absent(),
                Value<DateTime> updatedAt = const Value.absent(),
                Value<int> rowid = const Value.absent(),
              }) => CachedEventCursorsCompanion(
                streamKey: streamKey,
                deviceId: deviceId,
                accountId: accountId,
                lastSeq: lastSeq,
                lastFence: lastFence,
                updatedAt: updatedAt,
                rowid: rowid,
              ),
          createCompanionCallback:
              ({
                required String streamKey,
                Value<String> deviceId = const Value.absent(),
                Value<String> accountId = const Value.absent(),
                Value<int> lastSeq = const Value.absent(),
                Value<int> lastFence = const Value.absent(),
                required DateTime updatedAt,
                Value<int> rowid = const Value.absent(),
              }) => CachedEventCursorsCompanion.insert(
                streamKey: streamKey,
                deviceId: deviceId,
                accountId: accountId,
                lastSeq: lastSeq,
                lastFence: lastFence,
                updatedAt: updatedAt,
                rowid: rowid,
              ),
          withReferenceMapper: (p0) => p0
              .map(
                (e) => (
                  e.readTable<$CachedEventCursorsTable, CachedEventCursorRow>(
                    table,
                  ),
                  BaseReferences<
                    _$HugoCacheDb,
                    $CachedEventCursorsTable,
                    CachedEventCursorRow
                  >(db, table, e),
                ),
              )
              .toList(),
          prefetchHooksCallback: null,
        ),
      );
}

typedef $$CachedEventCursorsTableProcessedTableManager =
    ProcessedTableManager<
      _$HugoCacheDb,
      $CachedEventCursorsTable,
      CachedEventCursorRow,
      $$CachedEventCursorsTableFilterComposer,
      $$CachedEventCursorsTableOrderingComposer,
      $$CachedEventCursorsTableAnnotationComposer,
      $$CachedEventCursorsTableCreateCompanionBuilder,
      $$CachedEventCursorsTableUpdateCompanionBuilder,
      (
        CachedEventCursorRow,
        BaseReferences<
          _$HugoCacheDb,
          $CachedEventCursorsTable,
          CachedEventCursorRow
        >,
      ),
      CachedEventCursorRow,
      PrefetchHooks Function()
    >;
typedef $$CachedSyncMetaTableCreateCompanionBuilder =
    CachedSyncMetaCompanion Function({
      Value<String> accountId,
      required String scopeKey,
      required DateTime lastSyncedAt,
      Value<String?> nextCursor,
      Value<int> rowid,
    });
typedef $$CachedSyncMetaTableUpdateCompanionBuilder =
    CachedSyncMetaCompanion Function({
      Value<String> accountId,
      Value<String> scopeKey,
      Value<DateTime> lastSyncedAt,
      Value<String?> nextCursor,
      Value<int> rowid,
    });

class $$CachedSyncMetaTableFilterComposer
    extends Composer<_$HugoCacheDb, $CachedSyncMetaTable> {
  $$CachedSyncMetaTableFilterComposer({
    required super.$db,
    required super.$table,
    super.joinBuilder,
    super.$addJoinBuilderToRootComposer,
    super.$removeJoinBuilderFromRootComposer,
  });
  ColumnFilters<String> get accountId => $composableBuilder(
    column: $table.accountId,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get scopeKey => $composableBuilder(
    column: $table.scopeKey,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<DateTime> get lastSyncedAt => $composableBuilder(
    column: $table.lastSyncedAt,
    builder: (column) => ColumnFilters(column),
  );

  ColumnFilters<String> get nextCursor => $composableBuilder(
    column: $table.nextCursor,
    builder: (column) => ColumnFilters(column),
  );
}

class $$CachedSyncMetaTableOrderingComposer
    extends Composer<_$HugoCacheDb, $CachedSyncMetaTable> {
  $$CachedSyncMetaTableOrderingComposer({
    required super.$db,
    required super.$table,
    super.joinBuilder,
    super.$addJoinBuilderToRootComposer,
    super.$removeJoinBuilderFromRootComposer,
  });
  ColumnOrderings<String> get accountId => $composableBuilder(
    column: $table.accountId,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get scopeKey => $composableBuilder(
    column: $table.scopeKey,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<DateTime> get lastSyncedAt => $composableBuilder(
    column: $table.lastSyncedAt,
    builder: (column) => ColumnOrderings(column),
  );

  ColumnOrderings<String> get nextCursor => $composableBuilder(
    column: $table.nextCursor,
    builder: (column) => ColumnOrderings(column),
  );
}

class $$CachedSyncMetaTableAnnotationComposer
    extends Composer<_$HugoCacheDb, $CachedSyncMetaTable> {
  $$CachedSyncMetaTableAnnotationComposer({
    required super.$db,
    required super.$table,
    super.joinBuilder,
    super.$addJoinBuilderToRootComposer,
    super.$removeJoinBuilderFromRootComposer,
  });
  GeneratedColumn<String> get accountId =>
      $composableBuilder(column: $table.accountId, builder: (column) => column);

  GeneratedColumn<String> get scopeKey =>
      $composableBuilder(column: $table.scopeKey, builder: (column) => column);

  GeneratedColumn<DateTime> get lastSyncedAt => $composableBuilder(
    column: $table.lastSyncedAt,
    builder: (column) => column,
  );

  GeneratedColumn<String> get nextCursor => $composableBuilder(
    column: $table.nextCursor,
    builder: (column) => column,
  );
}

class $$CachedSyncMetaTableTableManager
    extends
        RootTableManager<
          _$HugoCacheDb,
          $CachedSyncMetaTable,
          CachedSyncMetaRow,
          $$CachedSyncMetaTableFilterComposer,
          $$CachedSyncMetaTableOrderingComposer,
          $$CachedSyncMetaTableAnnotationComposer,
          $$CachedSyncMetaTableCreateCompanionBuilder,
          $$CachedSyncMetaTableUpdateCompanionBuilder,
          (
            CachedSyncMetaRow,
            BaseReferences<
              _$HugoCacheDb,
              $CachedSyncMetaTable,
              CachedSyncMetaRow
            >,
          ),
          CachedSyncMetaRow,
          PrefetchHooks Function()
        > {
  $$CachedSyncMetaTableTableManager(
    _$HugoCacheDb db,
    $CachedSyncMetaTable table,
  ) : super(
        TableManagerState(
          db: db,
          table: table,
          createFilteringComposer: () =>
              $$CachedSyncMetaTableFilterComposer($db: db, $table: table),
          createOrderingComposer: () =>
              $$CachedSyncMetaTableOrderingComposer($db: db, $table: table),
          createComputedFieldComposer: () =>
              $$CachedSyncMetaTableAnnotationComposer($db: db, $table: table),
          updateCompanionCallback:
              ({
                Value<String> accountId = const Value.absent(),
                Value<String> scopeKey = const Value.absent(),
                Value<DateTime> lastSyncedAt = const Value.absent(),
                Value<String?> nextCursor = const Value.absent(),
                Value<int> rowid = const Value.absent(),
              }) => CachedSyncMetaCompanion(
                accountId: accountId,
                scopeKey: scopeKey,
                lastSyncedAt: lastSyncedAt,
                nextCursor: nextCursor,
                rowid: rowid,
              ),
          createCompanionCallback:
              ({
                Value<String> accountId = const Value.absent(),
                required String scopeKey,
                required DateTime lastSyncedAt,
                Value<String?> nextCursor = const Value.absent(),
                Value<int> rowid = const Value.absent(),
              }) => CachedSyncMetaCompanion.insert(
                accountId: accountId,
                scopeKey: scopeKey,
                lastSyncedAt: lastSyncedAt,
                nextCursor: nextCursor,
                rowid: rowid,
              ),
          withReferenceMapper: (p0) => p0
              .map(
                (e) => (
                  e.readTable<$CachedSyncMetaTable, CachedSyncMetaRow>(table),
                  BaseReferences<
                    _$HugoCacheDb,
                    $CachedSyncMetaTable,
                    CachedSyncMetaRow
                  >(db, table, e),
                ),
              )
              .toList(),
          prefetchHooksCallback: null,
        ),
      );
}

typedef $$CachedSyncMetaTableProcessedTableManager =
    ProcessedTableManager<
      _$HugoCacheDb,
      $CachedSyncMetaTable,
      CachedSyncMetaRow,
      $$CachedSyncMetaTableFilterComposer,
      $$CachedSyncMetaTableOrderingComposer,
      $$CachedSyncMetaTableAnnotationComposer,
      $$CachedSyncMetaTableCreateCompanionBuilder,
      $$CachedSyncMetaTableUpdateCompanionBuilder,
      (
        CachedSyncMetaRow,
        BaseReferences<_$HugoCacheDb, $CachedSyncMetaTable, CachedSyncMetaRow>,
      ),
      CachedSyncMetaRow,
      PrefetchHooks Function()
    >;

class $HugoCacheDbManager {
  final _$HugoCacheDb _db;
  $HugoCacheDbManager(this._db);
  $$CachedBotsTableTableManager get cachedBots =>
      $$CachedBotsTableTableManager(_db, _db.cachedBots);
  $$CachedConversationsTableTableManager get cachedConversations =>
      $$CachedConversationsTableTableManager(_db, _db.cachedConversations);
  $$CachedMessagesTableTableManager get cachedMessages =>
      $$CachedMessagesTableTableManager(_db, _db.cachedMessages);
  $$CachedApprovalsTableTableManager get cachedApprovals =>
      $$CachedApprovalsTableTableManager(_db, _db.cachedApprovals);
  $$CachedEventCursorsTableTableManager get cachedEventCursors =>
      $$CachedEventCursorsTableTableManager(_db, _db.cachedEventCursors);
  $$CachedSyncMetaTableTableManager get cachedSyncMeta =>
      $$CachedSyncMetaTableTableManager(_db, _db.cachedSyncMeta);
}

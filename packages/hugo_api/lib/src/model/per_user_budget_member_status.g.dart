// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'per_user_budget_member_status.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PerUserBudgetMemberStatusCWProxy {
  PerUserBudgetMemberStatus userId(String userId);

  PerUserBudgetMemberStatus displayName(String displayName);

  PerUserBudgetMemberStatus email(String email);

  PerUserBudgetMemberStatus role(String role);

  PerUserBudgetMemberStatus spendCents(int spendCents);

  PerUserBudgetMemberStatus spendMicros(int spendMicros);

  PerUserBudgetMemberStatus status(PerUserBudgetMemberStatusStatusEnum status);

  PerUserBudgetMemberStatus softAlertSentAt(DateTime? softAlertSentAt);

  PerUserBudgetMemberStatus softPct(int softPct);

  PerUserBudgetMemberStatus hardPct(int hardPct);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PerUserBudgetMemberStatus(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PerUserBudgetMemberStatus(...).copyWith(id: 12, name: "My name")
  /// ````
  PerUserBudgetMemberStatus call({
    String userId,
    String displayName,
    String email,
    String role,
    int spendCents,
    int spendMicros,
    PerUserBudgetMemberStatusStatusEnum status,
    DateTime? softAlertSentAt,
    int softPct,
    int hardPct,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPerUserBudgetMemberStatus.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPerUserBudgetMemberStatus.copyWith.fieldName(...)`
class _$PerUserBudgetMemberStatusCWProxyImpl
    implements _$PerUserBudgetMemberStatusCWProxy {
  const _$PerUserBudgetMemberStatusCWProxyImpl(this._value);

  final PerUserBudgetMemberStatus _value;

  @override
  PerUserBudgetMemberStatus userId(String userId) => this(userId: userId);

  @override
  PerUserBudgetMemberStatus displayName(String displayName) =>
      this(displayName: displayName);

  @override
  PerUserBudgetMemberStatus email(String email) => this(email: email);

  @override
  PerUserBudgetMemberStatus role(String role) => this(role: role);

  @override
  PerUserBudgetMemberStatus spendCents(int spendCents) =>
      this(spendCents: spendCents);

  @override
  PerUserBudgetMemberStatus spendMicros(int spendMicros) =>
      this(spendMicros: spendMicros);

  @override
  PerUserBudgetMemberStatus status(
    PerUserBudgetMemberStatusStatusEnum status,
  ) => this(status: status);

  @override
  PerUserBudgetMemberStatus softAlertSentAt(DateTime? softAlertSentAt) =>
      this(softAlertSentAt: softAlertSentAt);

  @override
  PerUserBudgetMemberStatus softPct(int softPct) => this(softPct: softPct);

  @override
  PerUserBudgetMemberStatus hardPct(int hardPct) => this(hardPct: hardPct);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PerUserBudgetMemberStatus(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PerUserBudgetMemberStatus(...).copyWith(id: 12, name: "My name")
  /// ````
  PerUserBudgetMemberStatus call({
    Object? userId = const $CopyWithPlaceholder(),
    Object? displayName = const $CopyWithPlaceholder(),
    Object? email = const $CopyWithPlaceholder(),
    Object? role = const $CopyWithPlaceholder(),
    Object? spendCents = const $CopyWithPlaceholder(),
    Object? spendMicros = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? softAlertSentAt = const $CopyWithPlaceholder(),
    Object? softPct = const $CopyWithPlaceholder(),
    Object? hardPct = const $CopyWithPlaceholder(),
  }) {
    return PerUserBudgetMemberStatus(
      userId: userId == const $CopyWithPlaceholder()
          ? _value.userId
          // ignore: cast_nullable_to_non_nullable
          : userId as String,
      displayName: displayName == const $CopyWithPlaceholder()
          ? _value.displayName
          // ignore: cast_nullable_to_non_nullable
          : displayName as String,
      email: email == const $CopyWithPlaceholder()
          ? _value.email
          // ignore: cast_nullable_to_non_nullable
          : email as String,
      role: role == const $CopyWithPlaceholder()
          ? _value.role
          // ignore: cast_nullable_to_non_nullable
          : role as String,
      spendCents: spendCents == const $CopyWithPlaceholder()
          ? _value.spendCents
          // ignore: cast_nullable_to_non_nullable
          : spendCents as int,
      spendMicros: spendMicros == const $CopyWithPlaceholder()
          ? _value.spendMicros
          // ignore: cast_nullable_to_non_nullable
          : spendMicros as int,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as PerUserBudgetMemberStatusStatusEnum,
      softAlertSentAt: softAlertSentAt == const $CopyWithPlaceholder()
          ? _value.softAlertSentAt
          // ignore: cast_nullable_to_non_nullable
          : softAlertSentAt as DateTime?,
      softPct: softPct == const $CopyWithPlaceholder()
          ? _value.softPct
          // ignore: cast_nullable_to_non_nullable
          : softPct as int,
      hardPct: hardPct == const $CopyWithPlaceholder()
          ? _value.hardPct
          // ignore: cast_nullable_to_non_nullable
          : hardPct as int,
    );
  }
}

extension $PerUserBudgetMemberStatusCopyWith on PerUserBudgetMemberStatus {
  /// Returns a callable class that can be used as follows: `instanceOfPerUserBudgetMemberStatus.copyWith(...)` or like so:`instanceOfPerUserBudgetMemberStatus.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PerUserBudgetMemberStatusCWProxy get copyWith =>
      _$PerUserBudgetMemberStatusCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PerUserBudgetMemberStatus _$PerUserBudgetMemberStatusFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PerUserBudgetMemberStatus',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const [
        'user_id',
        'display_name',
        'email',
        'role',
        'spend_cents',
        'spend_micros',
        'status',
        'soft_pct',
        'hard_pct',
      ],
    );
    final val = PerUserBudgetMemberStatus(
      userId: $checkedConvert('user_id', (v) => v as String),
      displayName: $checkedConvert('display_name', (v) => v as String),
      email: $checkedConvert('email', (v) => v as String),
      role: $checkedConvert('role', (v) => v as String),
      spendCents: $checkedConvert('spend_cents', (v) => (v as num).toInt()),
      spendMicros: $checkedConvert('spend_micros', (v) => (v as num).toInt()),
      status: $checkedConvert(
        'status',
        (v) => $enumDecode(_$PerUserBudgetMemberStatusStatusEnumEnumMap, v),
      ),
      softAlertSentAt: $checkedConvert(
        'soft_alert_sent_at',
        (v) => v == null ? null : DateTime.parse(v as String),
      ),
      softPct: $checkedConvert('soft_pct', (v) => (v as num).toInt()),
      hardPct: $checkedConvert('hard_pct', (v) => (v as num).toInt()),
    );
    return val;
  },
  fieldKeyMap: const {
    'userId': 'user_id',
    'displayName': 'display_name',
    'spendCents': 'spend_cents',
    'spendMicros': 'spend_micros',
    'softAlertSentAt': 'soft_alert_sent_at',
    'softPct': 'soft_pct',
    'hardPct': 'hard_pct',
  },
);

Map<String, dynamic> _$PerUserBudgetMemberStatusToJson(
  PerUserBudgetMemberStatus instance,
) => <String, dynamic>{
  'user_id': instance.userId,
  'display_name': instance.displayName,
  'email': instance.email,
  'role': instance.role,
  'spend_cents': instance.spendCents,
  'spend_micros': instance.spendMicros,
  'status': _$PerUserBudgetMemberStatusStatusEnumEnumMap[instance.status]!,
  'soft_alert_sent_at': ?instance.softAlertSentAt?.toIso8601String(),
  'soft_pct': instance.softPct,
  'hard_pct': instance.hardPct,
};

const _$PerUserBudgetMemberStatusStatusEnumEnumMap = {
  PerUserBudgetMemberStatusStatusEnum.ok: 'ok',
  PerUserBudgetMemberStatusStatusEnum.softAlertSent: 'soft_alert_sent',
  PerUserBudgetMemberStatusStatusEnum.hardStopped: 'hard_stopped',
};

// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'address_resolution.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$AddressResolutionCWProxy {
  AddressResolution address(String address);

  AddressResolution canonical(String? canonical);

  AddressResolution kind(AddressKind kind);

  AddressResolution botId(String botId);

  AddressResolution accountId(String? accountId);

  AddressResolution handle(String handle);

  AddressResolution taskSlug(String? taskSlug);

  AddressResolution routineId(String? routineId);

  AddressResolution latestRunId(String? latestRunId);

  AddressResolution peerInboundMode(PeerInboundMode? peerInboundMode);

  AddressResolution crossAccount(bool? crossAccount);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AddressResolution(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AddressResolution(...).copyWith(id: 12, name: "My name")
  /// ````
  AddressResolution call({
    String address,
    String? canonical,
    AddressKind kind,
    String botId,
    String? accountId,
    String handle,
    String? taskSlug,
    String? routineId,
    String? latestRunId,
    PeerInboundMode? peerInboundMode,
    bool? crossAccount,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfAddressResolution.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfAddressResolution.copyWith.fieldName(...)`
class _$AddressResolutionCWProxyImpl implements _$AddressResolutionCWProxy {
  const _$AddressResolutionCWProxyImpl(this._value);

  final AddressResolution _value;

  @override
  AddressResolution address(String address) => this(address: address);

  @override
  AddressResolution canonical(String? canonical) => this(canonical: canonical);

  @override
  AddressResolution kind(AddressKind kind) => this(kind: kind);

  @override
  AddressResolution botId(String botId) => this(botId: botId);

  @override
  AddressResolution accountId(String? accountId) => this(accountId: accountId);

  @override
  AddressResolution handle(String handle) => this(handle: handle);

  @override
  AddressResolution taskSlug(String? taskSlug) => this(taskSlug: taskSlug);

  @override
  AddressResolution routineId(String? routineId) => this(routineId: routineId);

  @override
  AddressResolution latestRunId(String? latestRunId) =>
      this(latestRunId: latestRunId);

  @override
  AddressResolution peerInboundMode(PeerInboundMode? peerInboundMode) =>
      this(peerInboundMode: peerInboundMode);

  @override
  AddressResolution crossAccount(bool? crossAccount) =>
      this(crossAccount: crossAccount);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AddressResolution(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AddressResolution(...).copyWith(id: 12, name: "My name")
  /// ````
  AddressResolution call({
    Object? address = const $CopyWithPlaceholder(),
    Object? canonical = const $CopyWithPlaceholder(),
    Object? kind = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? accountId = const $CopyWithPlaceholder(),
    Object? handle = const $CopyWithPlaceholder(),
    Object? taskSlug = const $CopyWithPlaceholder(),
    Object? routineId = const $CopyWithPlaceholder(),
    Object? latestRunId = const $CopyWithPlaceholder(),
    Object? peerInboundMode = const $CopyWithPlaceholder(),
    Object? crossAccount = const $CopyWithPlaceholder(),
  }) {
    return AddressResolution(
      address: address == const $CopyWithPlaceholder()
          ? _value.address
          // ignore: cast_nullable_to_non_nullable
          : address as String,
      canonical: canonical == const $CopyWithPlaceholder()
          ? _value.canonical
          // ignore: cast_nullable_to_non_nullable
          : canonical as String?,
      kind: kind == const $CopyWithPlaceholder()
          ? _value.kind
          // ignore: cast_nullable_to_non_nullable
          : kind as AddressKind,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String,
      accountId: accountId == const $CopyWithPlaceholder()
          ? _value.accountId
          // ignore: cast_nullable_to_non_nullable
          : accountId as String?,
      handle: handle == const $CopyWithPlaceholder()
          ? _value.handle
          // ignore: cast_nullable_to_non_nullable
          : handle as String,
      taskSlug: taskSlug == const $CopyWithPlaceholder()
          ? _value.taskSlug
          // ignore: cast_nullable_to_non_nullable
          : taskSlug as String?,
      routineId: routineId == const $CopyWithPlaceholder()
          ? _value.routineId
          // ignore: cast_nullable_to_non_nullable
          : routineId as String?,
      latestRunId: latestRunId == const $CopyWithPlaceholder()
          ? _value.latestRunId
          // ignore: cast_nullable_to_non_nullable
          : latestRunId as String?,
      peerInboundMode: peerInboundMode == const $CopyWithPlaceholder()
          ? _value.peerInboundMode
          // ignore: cast_nullable_to_non_nullable
          : peerInboundMode as PeerInboundMode?,
      crossAccount: crossAccount == const $CopyWithPlaceholder()
          ? _value.crossAccount
          // ignore: cast_nullable_to_non_nullable
          : crossAccount as bool?,
    );
  }
}

extension $AddressResolutionCopyWith on AddressResolution {
  /// Returns a callable class that can be used as follows: `instanceOfAddressResolution.copyWith(...)` or like so:`instanceOfAddressResolution.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$AddressResolutionCWProxy get copyWith =>
      _$AddressResolutionCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

AddressResolution _$AddressResolutionFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'AddressResolution',
      json,
      ($checkedConvert) {
        $checkKeys(
          json,
          requiredKeys: const ['address', 'kind', 'bot_id', 'handle'],
        );
        final val = AddressResolution(
          address: $checkedConvert('address', (v) => v as String),
          canonical: $checkedConvert('canonical', (v) => v as String?),
          kind: $checkedConvert(
            'kind',
            (v) => $enumDecode(_$AddressKindEnumMap, v),
          ),
          botId: $checkedConvert('bot_id', (v) => v as String),
          accountId: $checkedConvert('account_id', (v) => v as String?),
          handle: $checkedConvert('handle', (v) => v as String),
          taskSlug: $checkedConvert('task_slug', (v) => v as String?),
          routineId: $checkedConvert('routine_id', (v) => v as String?),
          latestRunId: $checkedConvert('latest_run_id', (v) => v as String?),
          peerInboundMode: $checkedConvert(
            'peer_inbound_mode',
            (v) => $enumDecodeNullable(_$PeerInboundModeEnumMap, v),
          ),
          crossAccount: $checkedConvert('cross_account', (v) => v as bool?),
        );
        return val;
      },
      fieldKeyMap: const {
        'botId': 'bot_id',
        'accountId': 'account_id',
        'taskSlug': 'task_slug',
        'routineId': 'routine_id',
        'latestRunId': 'latest_run_id',
        'peerInboundMode': 'peer_inbound_mode',
        'crossAccount': 'cross_account',
      },
    );

Map<String, dynamic> _$AddressResolutionToJson(AddressResolution instance) =>
    <String, dynamic>{
      'address': instance.address,
      'canonical': ?instance.canonical,
      'kind': _$AddressKindEnumMap[instance.kind]!,
      'bot_id': instance.botId,
      'account_id': ?instance.accountId,
      'handle': instance.handle,
      'task_slug': ?instance.taskSlug,
      'routine_id': ?instance.routineId,
      'latest_run_id': ?instance.latestRunId,
      'peer_inbound_mode': ?_$PeerInboundModeEnumMap[instance.peerInboundMode],
      'cross_account': ?instance.crossAccount,
    };

const _$AddressKindEnumMap = {AddressKind.bot: 'bot', AddressKind.task: 'task'};

const _$PeerInboundModeEnumMap = {
  PeerInboundMode.allowAll: 'allow_all',
  PeerInboundMode.approveRequests: 'approve_requests',
  PeerInboundMode.denyAll: 'deny_all',
};

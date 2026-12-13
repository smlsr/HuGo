// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'address_directory_entry.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$AddressDirectoryEntryCWProxy {
  AddressDirectoryEntry address(String address);

  AddressDirectoryEntry kind(AddressKind kind);

  AddressDirectoryEntry botId(String botId);

  AddressDirectoryEntry handle(String handle);

  AddressDirectoryEntry taskSlug(String? taskSlug);

  AddressDirectoryEntry displayName(String? displayName);

  AddressDirectoryEntry peerCard(String? peerCard);

  AddressDirectoryEntry peerInboundMode(PeerInboundMode? peerInboundMode);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AddressDirectoryEntry(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AddressDirectoryEntry(...).copyWith(id: 12, name: "My name")
  /// ````
  AddressDirectoryEntry call({
    String address,
    AddressKind kind,
    String botId,
    String handle,
    String? taskSlug,
    String? displayName,
    String? peerCard,
    PeerInboundMode? peerInboundMode,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfAddressDirectoryEntry.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfAddressDirectoryEntry.copyWith.fieldName(...)`
class _$AddressDirectoryEntryCWProxyImpl
    implements _$AddressDirectoryEntryCWProxy {
  const _$AddressDirectoryEntryCWProxyImpl(this._value);

  final AddressDirectoryEntry _value;

  @override
  AddressDirectoryEntry address(String address) => this(address: address);

  @override
  AddressDirectoryEntry kind(AddressKind kind) => this(kind: kind);

  @override
  AddressDirectoryEntry botId(String botId) => this(botId: botId);

  @override
  AddressDirectoryEntry handle(String handle) => this(handle: handle);

  @override
  AddressDirectoryEntry taskSlug(String? taskSlug) => this(taskSlug: taskSlug);

  @override
  AddressDirectoryEntry displayName(String? displayName) =>
      this(displayName: displayName);

  @override
  AddressDirectoryEntry peerCard(String? peerCard) => this(peerCard: peerCard);

  @override
  AddressDirectoryEntry peerInboundMode(PeerInboundMode? peerInboundMode) =>
      this(peerInboundMode: peerInboundMode);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AddressDirectoryEntry(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AddressDirectoryEntry(...).copyWith(id: 12, name: "My name")
  /// ````
  AddressDirectoryEntry call({
    Object? address = const $CopyWithPlaceholder(),
    Object? kind = const $CopyWithPlaceholder(),
    Object? botId = const $CopyWithPlaceholder(),
    Object? handle = const $CopyWithPlaceholder(),
    Object? taskSlug = const $CopyWithPlaceholder(),
    Object? displayName = const $CopyWithPlaceholder(),
    Object? peerCard = const $CopyWithPlaceholder(),
    Object? peerInboundMode = const $CopyWithPlaceholder(),
  }) {
    return AddressDirectoryEntry(
      address: address == const $CopyWithPlaceholder()
          ? _value.address
          // ignore: cast_nullable_to_non_nullable
          : address as String,
      kind: kind == const $CopyWithPlaceholder()
          ? _value.kind
          // ignore: cast_nullable_to_non_nullable
          : kind as AddressKind,
      botId: botId == const $CopyWithPlaceholder()
          ? _value.botId
          // ignore: cast_nullable_to_non_nullable
          : botId as String,
      handle: handle == const $CopyWithPlaceholder()
          ? _value.handle
          // ignore: cast_nullable_to_non_nullable
          : handle as String,
      taskSlug: taskSlug == const $CopyWithPlaceholder()
          ? _value.taskSlug
          // ignore: cast_nullable_to_non_nullable
          : taskSlug as String?,
      displayName: displayName == const $CopyWithPlaceholder()
          ? _value.displayName
          // ignore: cast_nullable_to_non_nullable
          : displayName as String?,
      peerCard: peerCard == const $CopyWithPlaceholder()
          ? _value.peerCard
          // ignore: cast_nullable_to_non_nullable
          : peerCard as String?,
      peerInboundMode: peerInboundMode == const $CopyWithPlaceholder()
          ? _value.peerInboundMode
          // ignore: cast_nullable_to_non_nullable
          : peerInboundMode as PeerInboundMode?,
    );
  }
}

extension $AddressDirectoryEntryCopyWith on AddressDirectoryEntry {
  /// Returns a callable class that can be used as follows: `instanceOfAddressDirectoryEntry.copyWith(...)` or like so:`instanceOfAddressDirectoryEntry.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$AddressDirectoryEntryCWProxy get copyWith =>
      _$AddressDirectoryEntryCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

AddressDirectoryEntry _$AddressDirectoryEntryFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'AddressDirectoryEntry',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const ['address', 'kind', 'bot_id', 'handle'],
    );
    final val = AddressDirectoryEntry(
      address: $checkedConvert('address', (v) => v as String),
      kind: $checkedConvert(
        'kind',
        (v) => $enumDecode(_$AddressKindEnumMap, v),
      ),
      botId: $checkedConvert('bot_id', (v) => v as String),
      handle: $checkedConvert('handle', (v) => v as String),
      taskSlug: $checkedConvert('task_slug', (v) => v as String?),
      displayName: $checkedConvert('display_name', (v) => v as String?),
      peerCard: $checkedConvert('peer_card', (v) => v as String?),
      peerInboundMode: $checkedConvert(
        'peer_inbound_mode',
        (v) => $enumDecodeNullable(_$PeerInboundModeEnumMap, v),
      ),
    );
    return val;
  },
  fieldKeyMap: const {
    'botId': 'bot_id',
    'taskSlug': 'task_slug',
    'displayName': 'display_name',
    'peerCard': 'peer_card',
    'peerInboundMode': 'peer_inbound_mode',
  },
);

Map<String, dynamic> _$AddressDirectoryEntryToJson(
  AddressDirectoryEntry instance,
) => <String, dynamic>{
  'address': instance.address,
  'kind': _$AddressKindEnumMap[instance.kind]!,
  'bot_id': instance.botId,
  'handle': instance.handle,
  'task_slug': ?instance.taskSlug,
  'display_name': ?instance.displayName,
  'peer_card': ?instance.peerCard,
  'peer_inbound_mode': ?_$PeerInboundModeEnumMap[instance.peerInboundMode],
};

const _$AddressKindEnumMap = {AddressKind.bot: 'bot', AddressKind.task: 'task'};

const _$PeerInboundModeEnumMap = {
  PeerInboundMode.allowAll: 'allow_all',
  PeerInboundMode.approveRequests: 'approve_requests',
  PeerInboundMode.denyAll: 'deny_all',
};

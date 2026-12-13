// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'run_message_block.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$RunMessageBlockCWProxy {
  RunMessageBlock kind(String kind);

  RunMessageBlock text(String? text);

  RunMessageBlock ref(String? ref);

  RunMessageBlock mimeType(String? mimeType);

  RunMessageBlock blobId(String? blobId);

  RunMessageBlock name(String? name);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RunMessageBlock(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RunMessageBlock(...).copyWith(id: 12, name: "My name")
  /// ````
  RunMessageBlock call({
    String kind,
    String? text,
    String? ref,
    String? mimeType,
    String? blobId,
    String? name,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfRunMessageBlock.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfRunMessageBlock.copyWith.fieldName(...)`
class _$RunMessageBlockCWProxyImpl implements _$RunMessageBlockCWProxy {
  const _$RunMessageBlockCWProxyImpl(this._value);

  final RunMessageBlock _value;

  @override
  RunMessageBlock kind(String kind) => this(kind: kind);

  @override
  RunMessageBlock text(String? text) => this(text: text);

  @override
  RunMessageBlock ref(String? ref) => this(ref: ref);

  @override
  RunMessageBlock mimeType(String? mimeType) => this(mimeType: mimeType);

  @override
  RunMessageBlock blobId(String? blobId) => this(blobId: blobId);

  @override
  RunMessageBlock name(String? name) => this(name: name);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `RunMessageBlock(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// RunMessageBlock(...).copyWith(id: 12, name: "My name")
  /// ````
  RunMessageBlock call({
    Object? kind = const $CopyWithPlaceholder(),
    Object? text = const $CopyWithPlaceholder(),
    Object? ref = const $CopyWithPlaceholder(),
    Object? mimeType = const $CopyWithPlaceholder(),
    Object? blobId = const $CopyWithPlaceholder(),
    Object? name = const $CopyWithPlaceholder(),
  }) {
    return RunMessageBlock(
      kind: kind == const $CopyWithPlaceholder()
          ? _value.kind
          // ignore: cast_nullable_to_non_nullable
          : kind as String,
      text: text == const $CopyWithPlaceholder()
          ? _value.text
          // ignore: cast_nullable_to_non_nullable
          : text as String?,
      ref: ref == const $CopyWithPlaceholder()
          ? _value.ref
          // ignore: cast_nullable_to_non_nullable
          : ref as String?,
      mimeType: mimeType == const $CopyWithPlaceholder()
          ? _value.mimeType
          // ignore: cast_nullable_to_non_nullable
          : mimeType as String?,
      blobId: blobId == const $CopyWithPlaceholder()
          ? _value.blobId
          // ignore: cast_nullable_to_non_nullable
          : blobId as String?,
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String?,
    );
  }
}

extension $RunMessageBlockCopyWith on RunMessageBlock {
  /// Returns a callable class that can be used as follows: `instanceOfRunMessageBlock.copyWith(...)` or like so:`instanceOfRunMessageBlock.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$RunMessageBlockCWProxy get copyWith => _$RunMessageBlockCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

RunMessageBlock _$RunMessageBlockFromJson(Map<String, dynamic> json) =>
    $checkedCreate(
      'RunMessageBlock',
      json,
      ($checkedConvert) {
        $checkKeys(json, requiredKeys: const ['kind']);
        final val = RunMessageBlock(
          kind: $checkedConvert('kind', (v) => v as String),
          text: $checkedConvert('text', (v) => v as String?),
          ref: $checkedConvert('ref', (v) => v as String?),
          mimeType: $checkedConvert('mime_type', (v) => v as String?),
          blobId: $checkedConvert('blob_id', (v) => v as String?),
          name: $checkedConvert('name', (v) => v as String?),
        );
        return val;
      },
      fieldKeyMap: const {'mimeType': 'mime_type', 'blobId': 'blob_id'},
    );

Map<String, dynamic> _$RunMessageBlockToJson(RunMessageBlock instance) =>
    <String, dynamic>{
      'kind': instance.kind,
      'text': ?instance.text,
      'ref': ?instance.ref,
      'mime_type': ?instance.mimeType,
      'blob_id': ?instance.blobId,
      'name': ?instance.name,
    };

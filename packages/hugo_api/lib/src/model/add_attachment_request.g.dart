// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'add_attachment_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$AddAttachmentRequestCWProxy {
  AddAttachmentRequest sha256(String sha256);

  AddAttachmentRequest filename(String filename);

  AddAttachmentRequest mimeType(String mimeType);

  AddAttachmentRequest sizeBytes(int sizeBytes);

  AddAttachmentRequest role(AttachmentRole? role);

  AddAttachmentRequest label(String? label);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AddAttachmentRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AddAttachmentRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  AddAttachmentRequest call({
    String sha256,
    String filename,
    String mimeType,
    int sizeBytes,
    AttachmentRole? role,
    String? label,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfAddAttachmentRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfAddAttachmentRequest.copyWith.fieldName(...)`
class _$AddAttachmentRequestCWProxyImpl
    implements _$AddAttachmentRequestCWProxy {
  const _$AddAttachmentRequestCWProxyImpl(this._value);

  final AddAttachmentRequest _value;

  @override
  AddAttachmentRequest sha256(String sha256) => this(sha256: sha256);

  @override
  AddAttachmentRequest filename(String filename) => this(filename: filename);

  @override
  AddAttachmentRequest mimeType(String mimeType) => this(mimeType: mimeType);

  @override
  AddAttachmentRequest sizeBytes(int sizeBytes) => this(sizeBytes: sizeBytes);

  @override
  AddAttachmentRequest role(AttachmentRole? role) => this(role: role);

  @override
  AddAttachmentRequest label(String? label) => this(label: label);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `AddAttachmentRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// AddAttachmentRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  AddAttachmentRequest call({
    Object? sha256 = const $CopyWithPlaceholder(),
    Object? filename = const $CopyWithPlaceholder(),
    Object? mimeType = const $CopyWithPlaceholder(),
    Object? sizeBytes = const $CopyWithPlaceholder(),
    Object? role = const $CopyWithPlaceholder(),
    Object? label = const $CopyWithPlaceholder(),
  }) {
    return AddAttachmentRequest(
      sha256: sha256 == const $CopyWithPlaceholder()
          ? _value.sha256
          // ignore: cast_nullable_to_non_nullable
          : sha256 as String,
      filename: filename == const $CopyWithPlaceholder()
          ? _value.filename
          // ignore: cast_nullable_to_non_nullable
          : filename as String,
      mimeType: mimeType == const $CopyWithPlaceholder()
          ? _value.mimeType
          // ignore: cast_nullable_to_non_nullable
          : mimeType as String,
      sizeBytes: sizeBytes == const $CopyWithPlaceholder()
          ? _value.sizeBytes
          // ignore: cast_nullable_to_non_nullable
          : sizeBytes as int,
      role: role == const $CopyWithPlaceholder()
          ? _value.role
          // ignore: cast_nullable_to_non_nullable
          : role as AttachmentRole?,
      label: label == const $CopyWithPlaceholder()
          ? _value.label
          // ignore: cast_nullable_to_non_nullable
          : label as String?,
    );
  }
}

extension $AddAttachmentRequestCopyWith on AddAttachmentRequest {
  /// Returns a callable class that can be used as follows: `instanceOfAddAttachmentRequest.copyWith(...)` or like so:`instanceOfAddAttachmentRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$AddAttachmentRequestCWProxy get copyWith =>
      _$AddAttachmentRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

AddAttachmentRequest _$AddAttachmentRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'AddAttachmentRequest',
  json,
  ($checkedConvert) {
    $checkKeys(
      json,
      requiredKeys: const ['sha256', 'filename', 'mime_type', 'size_bytes'],
    );
    final val = AddAttachmentRequest(
      sha256: $checkedConvert('sha256', (v) => v as String),
      filename: $checkedConvert('filename', (v) => v as String),
      mimeType: $checkedConvert('mime_type', (v) => v as String),
      sizeBytes: $checkedConvert('size_bytes', (v) => (v as num).toInt()),
      role: $checkedConvert(
        'role',
        (v) => $enumDecodeNullable(_$AttachmentRoleEnumMap, v),
      ),
      label: $checkedConvert('label', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {'mimeType': 'mime_type', 'sizeBytes': 'size_bytes'},
);

Map<String, dynamic> _$AddAttachmentRequestToJson(
  AddAttachmentRequest instance,
) => <String, dynamic>{
  'sha256': instance.sha256,
  'filename': instance.filename,
  'mime_type': instance.mimeType,
  'size_bytes': instance.sizeBytes,
  'role': ?_$AttachmentRoleEnumMap[instance.role],
  'label': ?instance.label,
};

const _$AttachmentRoleEnumMap = {
  AttachmentRole.input: 'input',
  AttachmentRole.artifact: 'artifact',
  AttachmentRole.report: 'report',
  AttachmentRole.screenshot: 'screenshot',
  AttachmentRole.toolResult: 'tool_result',
  AttachmentRole.export_: 'export',
  AttachmentRole.transferBundle: 'transfer_bundle',
};

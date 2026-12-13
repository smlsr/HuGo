// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'open_tunnel426_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$OpenTunnel426ResponseCWProxy {
  OpenTunnel426Response type(String type);

  OpenTunnel426Response title(String title);

  OpenTunnel426Response status(int status);

  OpenTunnel426Response code(String code);

  OpenTunnel426Response detail(String? detail);

  OpenTunnel426Response pointer(String? pointer);

  OpenTunnel426Response traceId(String? traceId);

  OpenTunnel426Response minSupportedVersion(String? minSupportedVersion);

  OpenTunnel426Response currentVersion(String? currentVersion);

  OpenTunnel426Response updateUrl(String? updateUrl);

  OpenTunnel426Response releaseNotesUrl(String? releaseNotesUrl);

  OpenTunnel426Response message(String? message);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `OpenTunnel426Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// OpenTunnel426Response(...).copyWith(id: 12, name: "My name")
  /// ````
  OpenTunnel426Response call({
    String type,
    String title,
    int status,
    String code,
    String? detail,
    String? pointer,
    String? traceId,
    String? minSupportedVersion,
    String? currentVersion,
    String? updateUrl,
    String? releaseNotesUrl,
    String? message,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfOpenTunnel426Response.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfOpenTunnel426Response.copyWith.fieldName(...)`
class _$OpenTunnel426ResponseCWProxyImpl
    implements _$OpenTunnel426ResponseCWProxy {
  const _$OpenTunnel426ResponseCWProxyImpl(this._value);

  final OpenTunnel426Response _value;

  @override
  OpenTunnel426Response type(String type) => this(type: type);

  @override
  OpenTunnel426Response title(String title) => this(title: title);

  @override
  OpenTunnel426Response status(int status) => this(status: status);

  @override
  OpenTunnel426Response code(String code) => this(code: code);

  @override
  OpenTunnel426Response detail(String? detail) => this(detail: detail);

  @override
  OpenTunnel426Response pointer(String? pointer) => this(pointer: pointer);

  @override
  OpenTunnel426Response traceId(String? traceId) => this(traceId: traceId);

  @override
  OpenTunnel426Response minSupportedVersion(String? minSupportedVersion) =>
      this(minSupportedVersion: minSupportedVersion);

  @override
  OpenTunnel426Response currentVersion(String? currentVersion) =>
      this(currentVersion: currentVersion);

  @override
  OpenTunnel426Response updateUrl(String? updateUrl) =>
      this(updateUrl: updateUrl);

  @override
  OpenTunnel426Response releaseNotesUrl(String? releaseNotesUrl) =>
      this(releaseNotesUrl: releaseNotesUrl);

  @override
  OpenTunnel426Response message(String? message) => this(message: message);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `OpenTunnel426Response(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// OpenTunnel426Response(...).copyWith(id: 12, name: "My name")
  /// ````
  OpenTunnel426Response call({
    Object? type = const $CopyWithPlaceholder(),
    Object? title = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? code = const $CopyWithPlaceholder(),
    Object? detail = const $CopyWithPlaceholder(),
    Object? pointer = const $CopyWithPlaceholder(),
    Object? traceId = const $CopyWithPlaceholder(),
    Object? minSupportedVersion = const $CopyWithPlaceholder(),
    Object? currentVersion = const $CopyWithPlaceholder(),
    Object? updateUrl = const $CopyWithPlaceholder(),
    Object? releaseNotesUrl = const $CopyWithPlaceholder(),
    Object? message = const $CopyWithPlaceholder(),
  }) {
    return OpenTunnel426Response(
      type: type == const $CopyWithPlaceholder()
          ? _value.type
          // ignore: cast_nullable_to_non_nullable
          : type as String,
      title: title == const $CopyWithPlaceholder()
          ? _value.title
          // ignore: cast_nullable_to_non_nullable
          : title as String,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as int,
      code: code == const $CopyWithPlaceholder()
          ? _value.code
          // ignore: cast_nullable_to_non_nullable
          : code as String,
      detail: detail == const $CopyWithPlaceholder()
          ? _value.detail
          // ignore: cast_nullable_to_non_nullable
          : detail as String?,
      pointer: pointer == const $CopyWithPlaceholder()
          ? _value.pointer
          // ignore: cast_nullable_to_non_nullable
          : pointer as String?,
      traceId: traceId == const $CopyWithPlaceholder()
          ? _value.traceId
          // ignore: cast_nullable_to_non_nullable
          : traceId as String?,
      minSupportedVersion: minSupportedVersion == const $CopyWithPlaceholder()
          ? _value.minSupportedVersion
          // ignore: cast_nullable_to_non_nullable
          : minSupportedVersion as String?,
      currentVersion: currentVersion == const $CopyWithPlaceholder()
          ? _value.currentVersion
          // ignore: cast_nullable_to_non_nullable
          : currentVersion as String?,
      updateUrl: updateUrl == const $CopyWithPlaceholder()
          ? _value.updateUrl
          // ignore: cast_nullable_to_non_nullable
          : updateUrl as String?,
      releaseNotesUrl: releaseNotesUrl == const $CopyWithPlaceholder()
          ? _value.releaseNotesUrl
          // ignore: cast_nullable_to_non_nullable
          : releaseNotesUrl as String?,
      message: message == const $CopyWithPlaceholder()
          ? _value.message
          // ignore: cast_nullable_to_non_nullable
          : message as String?,
    );
  }
}

extension $OpenTunnel426ResponseCopyWith on OpenTunnel426Response {
  /// Returns a callable class that can be used as follows: `instanceOfOpenTunnel426Response.copyWith(...)` or like so:`instanceOfOpenTunnel426Response.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$OpenTunnel426ResponseCWProxy get copyWith =>
      _$OpenTunnel426ResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

OpenTunnel426Response _$OpenTunnel426ResponseFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'OpenTunnel426Response',
  json,
  ($checkedConvert) {
    $checkKeys(json, requiredKeys: const ['type', 'title', 'status', 'code']);
    final val = OpenTunnel426Response(
      type: $checkedConvert('type', (v) => v as String),
      title: $checkedConvert('title', (v) => v as String),
      status: $checkedConvert('status', (v) => (v as num).toInt()),
      code: $checkedConvert('code', (v) => v as String),
      detail: $checkedConvert('detail', (v) => v as String?),
      pointer: $checkedConvert('pointer', (v) => v as String?),
      traceId: $checkedConvert('trace_id', (v) => v as String?),
      minSupportedVersion: $checkedConvert(
        'min_supported_version',
        (v) => v as String?,
      ),
      currentVersion: $checkedConvert('current_version', (v) => v as String?),
      updateUrl: $checkedConvert('update_url', (v) => v as String?),
      releaseNotesUrl: $checkedConvert(
        'release_notes_url',
        (v) => v as String?,
      ),
      message: $checkedConvert('message', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'traceId': 'trace_id',
    'minSupportedVersion': 'min_supported_version',
    'currentVersion': 'current_version',
    'updateUrl': 'update_url',
    'releaseNotesUrl': 'release_notes_url',
  },
);

Map<String, dynamic> _$OpenTunnel426ResponseToJson(
  OpenTunnel426Response instance,
) => <String, dynamic>{
  'type': instance.type,
  'title': instance.title,
  'status': instance.status,
  'code': instance.code,
  'detail': ?instance.detail,
  'pointer': ?instance.pointer,
  'trace_id': ?instance.traceId,
  'min_supported_version': ?instance.minSupportedVersion,
  'current_version': ?instance.currentVersion,
  'update_url': ?instance.updateUrl,
  'release_notes_url': ?instance.releaseNotesUrl,
  'message': ?instance.message,
};

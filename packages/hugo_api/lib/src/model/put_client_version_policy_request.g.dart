// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'put_client_version_policy_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PutClientVersionPolicyRequestCWProxy {
  PutClientVersionPolicyRequest minSupportedVersion(
    String? minSupportedVersion,
  );

  PutClientVersionPolicyRequest recommendedVersion(String? recommendedVersion);

  PutClientVersionPolicyRequest forceUpdate(bool? forceUpdate);

  PutClientVersionPolicyRequest updateUrl(String? updateUrl);

  PutClientVersionPolicyRequest releaseNotesUrl(String? releaseNotesUrl);

  PutClientVersionPolicyRequest message(String? message);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutClientVersionPolicyRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutClientVersionPolicyRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutClientVersionPolicyRequest call({
    String? minSupportedVersion,
    String? recommendedVersion,
    bool? forceUpdate,
    String? updateUrl,
    String? releaseNotesUrl,
    String? message,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPutClientVersionPolicyRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPutClientVersionPolicyRequest.copyWith.fieldName(...)`
class _$PutClientVersionPolicyRequestCWProxyImpl
    implements _$PutClientVersionPolicyRequestCWProxy {
  const _$PutClientVersionPolicyRequestCWProxyImpl(this._value);

  final PutClientVersionPolicyRequest _value;

  @override
  PutClientVersionPolicyRequest minSupportedVersion(
    String? minSupportedVersion,
  ) => this(minSupportedVersion: minSupportedVersion);

  @override
  PutClientVersionPolicyRequest recommendedVersion(
    String? recommendedVersion,
  ) => this(recommendedVersion: recommendedVersion);

  @override
  PutClientVersionPolicyRequest forceUpdate(bool? forceUpdate) =>
      this(forceUpdate: forceUpdate);

  @override
  PutClientVersionPolicyRequest updateUrl(String? updateUrl) =>
      this(updateUrl: updateUrl);

  @override
  PutClientVersionPolicyRequest releaseNotesUrl(String? releaseNotesUrl) =>
      this(releaseNotesUrl: releaseNotesUrl);

  @override
  PutClientVersionPolicyRequest message(String? message) =>
      this(message: message);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PutClientVersionPolicyRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PutClientVersionPolicyRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PutClientVersionPolicyRequest call({
    Object? minSupportedVersion = const $CopyWithPlaceholder(),
    Object? recommendedVersion = const $CopyWithPlaceholder(),
    Object? forceUpdate = const $CopyWithPlaceholder(),
    Object? updateUrl = const $CopyWithPlaceholder(),
    Object? releaseNotesUrl = const $CopyWithPlaceholder(),
    Object? message = const $CopyWithPlaceholder(),
  }) {
    return PutClientVersionPolicyRequest(
      minSupportedVersion: minSupportedVersion == const $CopyWithPlaceholder()
          ? _value.minSupportedVersion
          // ignore: cast_nullable_to_non_nullable
          : minSupportedVersion as String?,
      recommendedVersion: recommendedVersion == const $CopyWithPlaceholder()
          ? _value.recommendedVersion
          // ignore: cast_nullable_to_non_nullable
          : recommendedVersion as String?,
      forceUpdate: forceUpdate == const $CopyWithPlaceholder()
          ? _value.forceUpdate
          // ignore: cast_nullable_to_non_nullable
          : forceUpdate as bool?,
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

extension $PutClientVersionPolicyRequestCopyWith
    on PutClientVersionPolicyRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPutClientVersionPolicyRequest.copyWith(...)` or like so:`instanceOfPutClientVersionPolicyRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PutClientVersionPolicyRequestCWProxy get copyWith =>
      _$PutClientVersionPolicyRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PutClientVersionPolicyRequest _$PutClientVersionPolicyRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PutClientVersionPolicyRequest',
  json,
  ($checkedConvert) {
    final val = PutClientVersionPolicyRequest(
      minSupportedVersion: $checkedConvert(
        'min_supported_version',
        (v) => v as String?,
      ),
      recommendedVersion: $checkedConvert(
        'recommended_version',
        (v) => v as String?,
      ),
      forceUpdate: $checkedConvert('force_update', (v) => v as bool?),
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
    'minSupportedVersion': 'min_supported_version',
    'recommendedVersion': 'recommended_version',
    'forceUpdate': 'force_update',
    'updateUrl': 'update_url',
    'releaseNotesUrl': 'release_notes_url',
  },
);

Map<String, dynamic> _$PutClientVersionPolicyRequestToJson(
  PutClientVersionPolicyRequest instance,
) => <String, dynamic>{
  'min_supported_version': ?instance.minSupportedVersion,
  'recommended_version': ?instance.recommendedVersion,
  'force_update': ?instance.forceUpdate,
  'update_url': ?instance.updateUrl,
  'release_notes_url': ?instance.releaseNotesUrl,
  'message': ?instance.message,
};

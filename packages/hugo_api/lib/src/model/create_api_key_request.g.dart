// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'create_api_key_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$CreateApiKeyRequestCWProxy {
  CreateApiKeyRequest name(String? name);

  CreateApiKeyRequest scopes(List<String>? scopes);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CreateApiKeyRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CreateApiKeyRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CreateApiKeyRequest call({String? name, List<String>? scopes});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfCreateApiKeyRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfCreateApiKeyRequest.copyWith.fieldName(...)`
class _$CreateApiKeyRequestCWProxyImpl implements _$CreateApiKeyRequestCWProxy {
  const _$CreateApiKeyRequestCWProxyImpl(this._value);

  final CreateApiKeyRequest _value;

  @override
  CreateApiKeyRequest name(String? name) => this(name: name);

  @override
  CreateApiKeyRequest scopes(List<String>? scopes) => this(scopes: scopes);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `CreateApiKeyRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// CreateApiKeyRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  CreateApiKeyRequest call({
    Object? name = const $CopyWithPlaceholder(),
    Object? scopes = const $CopyWithPlaceholder(),
  }) {
    return CreateApiKeyRequest(
      name: name == const $CopyWithPlaceholder()
          ? _value.name
          // ignore: cast_nullable_to_non_nullable
          : name as String?,
      scopes: scopes == const $CopyWithPlaceholder()
          ? _value.scopes
          // ignore: cast_nullable_to_non_nullable
          : scopes as List<String>?,
    );
  }
}

extension $CreateApiKeyRequestCopyWith on CreateApiKeyRequest {
  /// Returns a callable class that can be used as follows: `instanceOfCreateApiKeyRequest.copyWith(...)` or like so:`instanceOfCreateApiKeyRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$CreateApiKeyRequestCWProxy get copyWith =>
      _$CreateApiKeyRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

CreateApiKeyRequest _$CreateApiKeyRequestFromJson(Map<String, dynamic> json) =>
    $checkedCreate('CreateApiKeyRequest', json, ($checkedConvert) {
      final val = CreateApiKeyRequest(
        name: $checkedConvert('name', (v) => v as String?),
        scopes: $checkedConvert(
          'scopes',
          (v) => (v as List<dynamic>?)?.map((e) => e as String).toList(),
        ),
      );
      return val;
    });

Map<String, dynamic> _$CreateApiKeyRequestToJson(
  CreateApiKeyRequest instance,
) => <String, dynamic>{'name': ?instance.name, 'scopes': ?instance.scopes};

// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'mcp_parse_response.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$McpParseResponseCWProxy {
  McpParseResponse kind(String kind);

  McpParseResponse drafts(List<McpParseDraft> drafts);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `McpParseResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// McpParseResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  McpParseResponse call({String kind, List<McpParseDraft> drafts});
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfMcpParseResponse.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfMcpParseResponse.copyWith.fieldName(...)`
class _$McpParseResponseCWProxyImpl implements _$McpParseResponseCWProxy {
  const _$McpParseResponseCWProxyImpl(this._value);

  final McpParseResponse _value;

  @override
  McpParseResponse kind(String kind) => this(kind: kind);

  @override
  McpParseResponse drafts(List<McpParseDraft> drafts) => this(drafts: drafts);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `McpParseResponse(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// McpParseResponse(...).copyWith(id: 12, name: "My name")
  /// ````
  McpParseResponse call({
    Object? kind = const $CopyWithPlaceholder(),
    Object? drafts = const $CopyWithPlaceholder(),
  }) {
    return McpParseResponse(
      kind: kind == const $CopyWithPlaceholder()
          ? _value.kind
          // ignore: cast_nullable_to_non_nullable
          : kind as String,
      drafts: drafts == const $CopyWithPlaceholder()
          ? _value.drafts
          // ignore: cast_nullable_to_non_nullable
          : drafts as List<McpParseDraft>,
    );
  }
}

extension $McpParseResponseCopyWith on McpParseResponse {
  /// Returns a callable class that can be used as follows: `instanceOfMcpParseResponse.copyWith(...)` or like so:`instanceOfMcpParseResponse.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$McpParseResponseCWProxy get copyWith => _$McpParseResponseCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

McpParseResponse _$McpParseResponseFromJson(Map<String, dynamic> json) =>
    $checkedCreate('McpParseResponse', json, ($checkedConvert) {
      $checkKeys(json, requiredKeys: const ['kind', 'drafts']);
      final val = McpParseResponse(
        kind: $checkedConvert('kind', (v) => v as String),
        drafts: $checkedConvert(
          'drafts',
          (v) => (v as List<dynamic>)
              .map((e) => McpParseDraft.fromJson(e as Map<String, dynamic>))
              .toList(),
        ),
      );
      return val;
    });

Map<String, dynamic> _$McpParseResponseToJson(McpParseResponse instance) =>
    <String, dynamic>{
      'kind': instance.kind,
      'drafts': instance.drafts.map((e) => e.toJson()).toList(),
    };

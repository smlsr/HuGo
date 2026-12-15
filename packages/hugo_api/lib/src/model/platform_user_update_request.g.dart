// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'platform_user_update_request.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$PlatformUserUpdateRequestCWProxy {
  PlatformUserUpdateRequest displayName(String? displayName);

  PlatformUserUpdateRequest status(PlatformUserUpdateRequestStatusEnum? status);

  PlatformUserUpdateRequest planId(String? planId);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformUserUpdateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformUserUpdateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformUserUpdateRequest call({
    String? displayName,
    PlatformUserUpdateRequestStatusEnum? status,
    String? planId,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfPlatformUserUpdateRequest.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfPlatformUserUpdateRequest.copyWith.fieldName(...)`
class _$PlatformUserUpdateRequestCWProxyImpl
    implements _$PlatformUserUpdateRequestCWProxy {
  const _$PlatformUserUpdateRequestCWProxyImpl(this._value);

  final PlatformUserUpdateRequest _value;

  @override
  PlatformUserUpdateRequest displayName(String? displayName) =>
      this(displayName: displayName);

  @override
  PlatformUserUpdateRequest status(
    PlatformUserUpdateRequestStatusEnum? status,
  ) => this(status: status);

  @override
  PlatformUserUpdateRequest planId(String? planId) => this(planId: planId);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `PlatformUserUpdateRequest(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// PlatformUserUpdateRequest(...).copyWith(id: 12, name: "My name")
  /// ````
  PlatformUserUpdateRequest call({
    Object? displayName = const $CopyWithPlaceholder(),
    Object? status = const $CopyWithPlaceholder(),
    Object? planId = const $CopyWithPlaceholder(),
  }) {
    return PlatformUserUpdateRequest(
      displayName: displayName == const $CopyWithPlaceholder()
          ? _value.displayName
          // ignore: cast_nullable_to_non_nullable
          : displayName as String?,
      status: status == const $CopyWithPlaceholder()
          ? _value.status
          // ignore: cast_nullable_to_non_nullable
          : status as PlatformUserUpdateRequestStatusEnum?,
      planId: planId == const $CopyWithPlaceholder()
          ? _value.planId
          // ignore: cast_nullable_to_non_nullable
          : planId as String?,
    );
  }
}

extension $PlatformUserUpdateRequestCopyWith on PlatformUserUpdateRequest {
  /// Returns a callable class that can be used as follows: `instanceOfPlatformUserUpdateRequest.copyWith(...)` or like so:`instanceOfPlatformUserUpdateRequest.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$PlatformUserUpdateRequestCWProxy get copyWith =>
      _$PlatformUserUpdateRequestCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

PlatformUserUpdateRequest _$PlatformUserUpdateRequestFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'PlatformUserUpdateRequest',
  json,
  ($checkedConvert) {
    final val = PlatformUserUpdateRequest(
      displayName: $checkedConvert('display_name', (v) => v as String?),
      status: $checkedConvert(
        'status',
        (v) => $enumDecodeNullable(
          _$PlatformUserUpdateRequestStatusEnumEnumMap,
          v,
        ),
      ),
      planId: $checkedConvert('plan_id', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {'displayName': 'display_name', 'planId': 'plan_id'},
);

Map<String, dynamic> _$PlatformUserUpdateRequestToJson(
  PlatformUserUpdateRequest instance,
) => <String, dynamic>{
  'display_name': ?instance.displayName,
  'status': ?_$PlatformUserUpdateRequestStatusEnumEnumMap[instance.status],
  'plan_id': ?instance.planId,
};

const _$PlatformUserUpdateRequestStatusEnumEnumMap = {
  PlatformUserUpdateRequestStatusEnum.active: 'active',
  PlatformUserUpdateRequestStatusEnum.invited: 'invited',
  PlatformUserUpdateRequestStatusEnum.blocked: 'blocked',
  PlatformUserUpdateRequestStatusEnum.suspended: 'suspended',
  PlatformUserUpdateRequestStatusEnum.disabled: 'disabled',
};

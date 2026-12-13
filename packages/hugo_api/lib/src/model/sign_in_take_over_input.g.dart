// GENERATED CODE - DO NOT MODIFY BY HAND

part of 'sign_in_take_over_input.dart';

// **************************************************************************
// CopyWithGenerator
// **************************************************************************

abstract class _$SignInTakeOverInputCWProxy {
  SignInTakeOverInput holderId(String? holderId);

  SignInTakeOverInput handoffMode(
    SignInTakeOverInputHandoffModeEnum? handoffMode,
  );

  SignInTakeOverInput refreshLiveView(bool? refreshLiveView);

  SignInTakeOverInput note(String? note);

  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SignInTakeOverInput(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SignInTakeOverInput(...).copyWith(id: 12, name: "My name")
  /// ````
  SignInTakeOverInput call({
    String? holderId,
    SignInTakeOverInputHandoffModeEnum? handoffMode,
    bool? refreshLiveView,
    String? note,
  });
}

/// Proxy class for `copyWith` functionality. This is a callable class and can be used as follows: `instanceOfSignInTakeOverInput.copyWith(...)`. Additionally contains functions for specific fields e.g. `instanceOfSignInTakeOverInput.copyWith.fieldName(...)`
class _$SignInTakeOverInputCWProxyImpl implements _$SignInTakeOverInputCWProxy {
  const _$SignInTakeOverInputCWProxyImpl(this._value);

  final SignInTakeOverInput _value;

  @override
  SignInTakeOverInput holderId(String? holderId) => this(holderId: holderId);

  @override
  SignInTakeOverInput handoffMode(
    SignInTakeOverInputHandoffModeEnum? handoffMode,
  ) => this(handoffMode: handoffMode);

  @override
  SignInTakeOverInput refreshLiveView(bool? refreshLiveView) =>
      this(refreshLiveView: refreshLiveView);

  @override
  SignInTakeOverInput note(String? note) => this(note: note);

  @override
  /// This function **does support** nullification of nullable fields. All `null` values passed to `non-nullable` fields will be ignored. You can also use `SignInTakeOverInput(...).copyWith.fieldName(...)` to override fields one at a time with nullification support.
  ///
  /// Usage
  /// ```dart
  /// SignInTakeOverInput(...).copyWith(id: 12, name: "My name")
  /// ````
  SignInTakeOverInput call({
    Object? holderId = const $CopyWithPlaceholder(),
    Object? handoffMode = const $CopyWithPlaceholder(),
    Object? refreshLiveView = const $CopyWithPlaceholder(),
    Object? note = const $CopyWithPlaceholder(),
  }) {
    return SignInTakeOverInput(
      holderId: holderId == const $CopyWithPlaceholder()
          ? _value.holderId
          // ignore: cast_nullable_to_non_nullable
          : holderId as String?,
      handoffMode: handoffMode == const $CopyWithPlaceholder()
          ? _value.handoffMode
          // ignore: cast_nullable_to_non_nullable
          : handoffMode as SignInTakeOverInputHandoffModeEnum?,
      refreshLiveView: refreshLiveView == const $CopyWithPlaceholder()
          ? _value.refreshLiveView
          // ignore: cast_nullable_to_non_nullable
          : refreshLiveView as bool?,
      note: note == const $CopyWithPlaceholder()
          ? _value.note
          // ignore: cast_nullable_to_non_nullable
          : note as String?,
    );
  }
}

extension $SignInTakeOverInputCopyWith on SignInTakeOverInput {
  /// Returns a callable class that can be used as follows: `instanceOfSignInTakeOverInput.copyWith(...)` or like so:`instanceOfSignInTakeOverInput.copyWith.fieldName(...)`.
  // ignore: library_private_types_in_public_api
  _$SignInTakeOverInputCWProxy get copyWith =>
      _$SignInTakeOverInputCWProxyImpl(this);
}

// **************************************************************************
// JsonSerializableGenerator
// **************************************************************************

SignInTakeOverInput _$SignInTakeOverInputFromJson(
  Map<String, dynamic> json,
) => $checkedCreate(
  'SignInTakeOverInput',
  json,
  ($checkedConvert) {
    final val = SignInTakeOverInput(
      holderId: $checkedConvert('holder_id', (v) => v as String?),
      handoffMode: $checkedConvert(
        'handoff_mode',
        (v) =>
            $enumDecodeNullable(_$SignInTakeOverInputHandoffModeEnumEnumMap, v),
      ),
      refreshLiveView: $checkedConvert('refresh_live_view', (v) => v as bool?),
      note: $checkedConvert('note', (v) => v as String?),
    );
    return val;
  },
  fieldKeyMap: const {
    'holderId': 'holder_id',
    'handoffMode': 'handoff_mode',
    'refreshLiveView': 'refresh_live_view',
  },
);

Map<String, dynamic> _$SignInTakeOverInputToJson(
  SignInTakeOverInput instance,
) => <String, dynamic>{
  'holder_id': ?instance.holderId,
  'handoff_mode':
      ?_$SignInTakeOverInputHandoffModeEnumEnumMap[instance.handoffMode],
  'refresh_live_view': ?instance.refreshLiveView,
  'note': ?instance.note,
};

const _$SignInTakeOverInputHandoffModeEnumEnumMap = {
  SignInTakeOverInputHandoffModeEnum.boxScreencast: 'box_screencast',
  SignInTakeOverInputHandoffModeEnum.providerLiveView: 'provider_live_view',
  SignInTakeOverInputHandoffModeEnum.localHostWindow: 'local_host_window',
};

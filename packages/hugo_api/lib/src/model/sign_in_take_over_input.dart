//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'sign_in_take_over_input.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class SignInTakeOverInput {
  /// Returns a new [SignInTakeOverInput] instance.
  SignInTakeOverInput({

     this.holderId,

     this.handoffMode,

     this.refreshLiveView,

     this.note,
  });

      /// Optional viewer or actor identifier requesting the takeover lease (defaults to caller subject).
  @JsonKey(
    
    name: r'holder_id',
    required: false,
    includeIfNull: false,
  )


  final String? holderId;



      /// Optional explicit CR-007 handoff mode override.
  @JsonKey(
    
    name: r'handoff_mode',
    required: false,
    includeIfNull: false,
  )


  final SignInTakeOverInputHandoffModeEnum? handoffMode;



      /// Request a refreshed provider Live View handoff when near expiry.
  @JsonKey(
    
    name: r'refresh_live_view',
    required: false,
    includeIfNull: false,
  )


  final bool? refreshLiveView;



      /// Optional non-secret operator note.
  @JsonKey(
    
    name: r'note',
    required: false,
    includeIfNull: false,
  )


  final String? note;





    @override
    bool operator ==(Object other) => identical(this, other) || other is SignInTakeOverInput &&
      other.holderId == holderId &&
      other.handoffMode == handoffMode &&
      other.refreshLiveView == refreshLiveView &&
      other.note == note;

    @override
    int get hashCode =>
        holderId.hashCode +
        handoffMode.hashCode +
        refreshLiveView.hashCode +
        note.hashCode;

  factory SignInTakeOverInput.fromJson(Map<String, dynamic> json) => _$SignInTakeOverInputFromJson(json);

  Map<String, dynamic> toJson() => _$SignInTakeOverInputToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

/// Optional explicit CR-007 handoff mode override.
enum SignInTakeOverInputHandoffModeEnum {
@JsonValue(r'box_screencast')
boxScreencast(r'box_screencast'),
@JsonValue(r'provider_live_view')
providerLiveView(r'provider_live_view'),
@JsonValue(r'local_host_window')
localHostWindow(r'local_host_window');

const SignInTakeOverInputHandoffModeEnum(this.value);

final String value;

@override
String toString() => value;
}



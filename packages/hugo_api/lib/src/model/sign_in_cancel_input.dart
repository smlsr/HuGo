//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'sign_in_cancel_input.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class SignInCancelInput {
  /// Returns a new [SignInCancelInput] instance.
  SignInCancelInput({

     this.reason,
  });

      /// Optional non-secret cancellation reason.
  @JsonKey(
    
    name: r'reason',
    required: false,
    includeIfNull: false,
  )


  final String? reason;





    @override
    bool operator ==(Object other) => identical(this, other) || other is SignInCancelInput &&
      other.reason == reason;

    @override
    int get hashCode =>
        reason.hashCode;

  factory SignInCancelInput.fromJson(Map<String, dynamic> json) => _$SignInCancelInputFromJson(json);

  Map<String, dynamic> toJson() => _$SignInCancelInputToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


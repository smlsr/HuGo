//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'sign_in_finish_input.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class SignInFinishInput {
  /// Returns a new [SignInFinishInput] instance.
  SignInFinishInput({

     this.note,
  });

      /// Optional non-secret completion note.
  @JsonKey(
    
    name: r'note',
    required: false,
    includeIfNull: false,
  )


  final String? note;





    @override
    bool operator ==(Object other) => identical(this, other) || other is SignInFinishInput &&
      other.note == note;

    @override
    int get hashCode =>
        note.hashCode;

  factory SignInFinishInput.fromJson(Map<String, dynamic> json) => _$SignInFinishInputFromJson(json);

  Map<String, dynamic> toJson() => _$SignInFinishInputToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'computer_control.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ComputerControl {
  /// Returns a new [ComputerControl] instance.
  ComputerControl({

     this.computerId,

     this.outcome,
  });

      /// Target companion computer identifier.
  @JsonKey(
    
    name: r'computer_id',
    required: false,
    includeIfNull: false,
  )


  final String? computerId;



      /// Machine-readable outcome label for the control action.
  @JsonKey(
    
    name: r'outcome',
    required: false,
    includeIfNull: false,
  )


  final String? outcome;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ComputerControl &&
      other.computerId == computerId &&
      other.outcome == outcome;

    @override
    int get hashCode =>
        computerId.hashCode +
        outcome.hashCode;

  factory ComputerControl.fromJson(Map<String, dynamic> json) => _$ComputerControlFromJson(json);

  Map<String, dynamic> toJson() => _$ComputerControlToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


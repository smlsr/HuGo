//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/policy_test_action.dart';
import 'package:hugo_api/src/model/policy_rule_input.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'policy_test_input.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class PolicyTestInput {
  /// Returns a new [PolicyTestInput] instance.
  PolicyTestInput({

     this.action,

     this.rules,

     this.includeStored,

     this.mode,

     this.deviceId,

     this.forward,
  });

  @JsonKey(
    
    name: r'action',
    required: false,
    includeIfNull: false,
  )


  final PolicyTestAction? action;



      /// Optional candidate policy rules to evaluate (compiled and validated before evaluation).
  @JsonKey(
    
    name: r'rules',
    required: false,
    includeIfNull: false,
  )


  final List<PolicyRuleInput>? rules;



      /// Whether to include persisted account policy rules alongside candidate `rules` (defaults to `true` when `rules` is omitted).
  @JsonKey(
    
    name: r'include_stored',
    required: false,
    includeIfNull: false,
  )


  final bool? includeStored;



      /// Bot approval mode used in Step 5 (`ask`, `auto`, or `full`; defaults to `ask`).
  @JsonKey(
    
    name: r'mode',
    required: false,
    includeIfNull: false,
  )


  final String? mode;



      /// Optional paired device ULID when `forward` is true.
  @JsonKey(
    
    name: r'device_id',
    required: false,
    includeIfNull: false,
  )


  final String? deviceId;



      /// When true, forwards the test request through the live device tunnel (`503 bot_offline` if disconnected).
  @JsonKey(
    
    name: r'forward',
    required: false,
    includeIfNull: false,
  )


  final bool? forward;





    @override
    bool operator ==(Object other) => identical(this, other) || other is PolicyTestInput &&
      other.action == action &&
      other.rules == rules &&
      other.includeStored == includeStored &&
      other.mode == mode &&
      other.deviceId == deviceId &&
      other.forward == forward;

    @override
    int get hashCode =>
        action.hashCode +
        rules.hashCode +
        includeStored.hashCode +
        mode.hashCode +
        deviceId.hashCode +
        forward.hashCode;

  factory PolicyTestInput.fromJson(Map<String, dynamic> json) => _$PolicyTestInputFromJson(json);

  Map<String, dynamic> toJson() => _$PolicyTestInputToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


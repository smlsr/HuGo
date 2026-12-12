//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'assignment_party.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class AssignmentParty {
  /// Returns a new [AssignmentParty] instance.
  AssignmentParty({

    required  this.kind,

    required  this.id,

     this.botId,

     this.conversationId,

     this.runId,

     this.waitId,

     this.delegatedByUser,

     this.approvalMode,
  });

  @JsonKey(
    
    name: r'kind',
    required: true,
    includeIfNull: false,
  )


  final AssignmentPartyKindEnum kind;



  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



  @JsonKey(
    
    name: r'conversation_id',
    required: false,
    includeIfNull: false,
  )


  final String? conversationId;



  @JsonKey(
    
    name: r'run_id',
    required: false,
    includeIfNull: false,
  )


  final String? runId;



  @JsonKey(
    
    name: r'wait_id',
    required: false,
    includeIfNull: false,
  )


  final String? waitId;



  @JsonKey(
    
    name: r'delegated_by_user',
    required: false,
    includeIfNull: false,
  )


  final String? delegatedByUser;



  @JsonKey(
    
    name: r'approval_mode',
    required: false,
    includeIfNull: false,
  )


  final AssignmentPartyApprovalModeEnum? approvalMode;





    @override
    bool operator ==(Object other) => identical(this, other) || other is AssignmentParty &&
      other.kind == kind &&
      other.id == id &&
      other.botId == botId &&
      other.conversationId == conversationId &&
      other.runId == runId &&
      other.waitId == waitId &&
      other.delegatedByUser == delegatedByUser &&
      other.approvalMode == approvalMode;

    @override
    int get hashCode =>
        kind.hashCode +
        id.hashCode +
        botId.hashCode +
        conversationId.hashCode +
        runId.hashCode +
        waitId.hashCode +
        delegatedByUser.hashCode +
        approvalMode.hashCode;

  factory AssignmentParty.fromJson(Map<String, dynamic> json) => _$AssignmentPartyFromJson(json);

  Map<String, dynamic> toJson() => _$AssignmentPartyToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

enum AssignmentPartyKindEnum {
@JsonValue(r'bot')
bot(r'bot'),
@JsonValue(r'person')
person(r'person'),
@JsonValue(r'routine')
routine(r'routine');

const AssignmentPartyKindEnum(this.value);

final String value;

@override
String toString() => value;
}


enum AssignmentPartyApprovalModeEnum {
@JsonValue(r'ask')
ask(r'ask'),
@JsonValue(r'auto')
auto(r'auto'),
@JsonValue(r'full')
full(r'full');

const AssignmentPartyApprovalModeEnum(this.value);

final String value;

@override
String toString() => value;
}



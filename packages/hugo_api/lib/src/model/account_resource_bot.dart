//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'account_resource_bot.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class AccountResourceBot {
  /// Returns a new [AccountResourceBot] instance.
  AccountResourceBot({

    required  this.id,

    required  this.name,

     this.description,

     this.approvalMode,
  });

  @JsonKey(
    
    name: r'id',
    required: true,
    includeIfNull: false,
  )


  final String id;



  @JsonKey(
    
    name: r'name',
    required: true,
    includeIfNull: false,
  )


  final String name;



  @JsonKey(
    
    name: r'description',
    required: false,
    includeIfNull: false,
  )


  final String? description;



  @JsonKey(
    
    name: r'approval_mode',
    required: false,
    includeIfNull: false,
  )


  final String? approvalMode;





    @override
    bool operator ==(Object other) => identical(this, other) || other is AccountResourceBot &&
      other.id == id &&
      other.name == name &&
      other.description == description &&
      other.approvalMode == approvalMode;

    @override
    int get hashCode =>
        id.hashCode +
        name.hashCode +
        description.hashCode +
        approvalMode.hashCode;

  factory AccountResourceBot.fromJson(Map<String, dynamic> json) => _$AccountResourceBotFromJson(json);

  Map<String, dynamic> toJson() => _$AccountResourceBotToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


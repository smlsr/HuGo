//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'channel_member.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ChannelMember {
  /// Returns a new [ChannelMember] instance.
  ChannelMember({

    required  this.memberKind,

    required  this.memberId,
  });

      /// Member discriminator (`bot` or `user`).
  @JsonKey(
    
    name: r'member_kind',
    required: true,
    includeIfNull: false,
  )


  final ChannelMemberMemberKindEnum memberKind;



      /// ULID of the member bot or user.
  @JsonKey(
    
    name: r'member_id',
    required: true,
    includeIfNull: false,
  )


  final String memberId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ChannelMember &&
      other.memberKind == memberKind &&
      other.memberId == memberId;

    @override
    int get hashCode =>
        memberKind.hashCode +
        memberId.hashCode;

  factory ChannelMember.fromJson(Map<String, dynamic> json) => _$ChannelMemberFromJson(json);

  Map<String, dynamic> toJson() => _$ChannelMemberToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}

/// Member discriminator (`bot` or `user`).
enum ChannelMemberMemberKindEnum {
@JsonValue(r'bot')
bot(r'bot'),
@JsonValue(r'user')
user(r'user');

const ChannelMemberMemberKindEnum(this.value);

final String value;

@override
String toString() => value;
}



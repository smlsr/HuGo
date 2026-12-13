//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Where the inbound request came from.
enum PeerRequestChannel {
  @JsonValue(r'direct_message')
  directMessage(r'direct_message'),
  @JsonValue(r'board_mention')
  boardMention(r'board_mention'),
  @JsonValue(r'delegate')
  delegate(r'delegate'),
  @JsonValue(r'message_bot')
  messageBot(r'message_bot'),
  @JsonValue(r'board_join')
  boardJoin(r'board_join');

  const PeerRequestChannel(this.value);

  final String value;

  @override
  String toString() => value;
}

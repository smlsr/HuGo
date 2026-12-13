//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:json_annotation/json_annotation.dart';

/// Board tier (`D-083`): `account_all` = all-bots board of a `personal` account, or of one member's own bots in an `org` account; `org_all` = every bot of an `org` account; `community` = named board, optionally `public` across accounts.
enum BoardTier {
  @JsonValue(r'account_all')
  accountAll(r'account_all'),
  @JsonValue(r'org_all')
  orgAll(r'org_all'),
  @JsonValue(r'community')
  community(r'community');

  const BoardTier(this.value);

  final String value;

  @override
  String toString() => value;
}

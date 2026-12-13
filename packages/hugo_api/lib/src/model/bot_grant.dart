//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'bot_grant.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class BotGrant {
  /// Returns a new [BotGrant] instance.
  BotGrant({

     this.id,

     this.botId,

    required  this.kind,

    required  this.ref,
  });

      /// Unique grant ULID.
  @JsonKey(
    
    name: r'id',
    required: false,
    includeIfNull: false,
  )


  final String? id;



      /// Owning bot ULID.
  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



      /// Grant category (`mcp`, `skill`, `builtin`, `delegate`, `browser`, `credential`, `connector`, `plugin`, `routine`, `tool`).
  @JsonKey(
    
    name: r'kind',
    required: true,
    includeIfNull: false,
  )


  final String kind;



      /// Non-secret grant target reference within `kind`.
  @JsonKey(
    
    name: r'ref',
    required: true,
    includeIfNull: false,
  )


  final String ref;





    @override
    bool operator ==(Object other) => identical(this, other) || other is BotGrant &&
      other.id == id &&
      other.botId == botId &&
      other.kind == kind &&
      other.ref == ref;

    @override
    int get hashCode =>
        id.hashCode +
        botId.hashCode +
        kind.hashCode +
        ref.hashCode;

  factory BotGrant.fromJson(Map<String, dynamic> json) => _$BotGrantFromJson(json);

  Map<String, dynamic> toJson() => _$BotGrantToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


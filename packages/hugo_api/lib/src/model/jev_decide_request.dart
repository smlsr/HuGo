//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/jev_selection_mode.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'jev_decide_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class JevDecideRequest {
  /// Returns a new [JevDecideRequest] instance.
  JevDecideRequest({

    required  this.selectionMode,

     this.prompt,

     this.directModelRef,

     this.profileId,

     this.profileSlug,

     this.botId,

     this.runId,

     this.conversationId,

     this.idempotencyKey,

     this.dryRun,
  });

  @JsonKey(
    
    name: r'selection_mode',
    required: true,
    includeIfNull: false,
  )


  final JevSelectionMode selectionMode;



  @JsonKey(
    
    name: r'prompt',
    required: false,
    includeIfNull: false,
  )


  final String? prompt;



  @JsonKey(
    
    name: r'direct_model_ref',
    required: false,
    includeIfNull: false,
  )


  final String? directModelRef;



  @JsonKey(
    
    name: r'profile_id',
    required: false,
    includeIfNull: false,
  )


  final String? profileId;



  @JsonKey(
    
    name: r'profile_slug',
    required: false,
    includeIfNull: false,
  )


  final String? profileSlug;



  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



  @JsonKey(
    
    name: r'run_id',
    required: false,
    includeIfNull: false,
  )


  final String? runId;



  @JsonKey(
    
    name: r'conversation_id',
    required: false,
    includeIfNull: false,
  )


  final String? conversationId;



  @JsonKey(
    
    name: r'idempotency_key',
    required: false,
    includeIfNull: false,
  )


  final String? idempotencyKey;



  @JsonKey(
    
    name: r'dry_run',
    required: false,
    includeIfNull: false,
  )


  final bool? dryRun;





    @override
    bool operator ==(Object other) => identical(this, other) || other is JevDecideRequest &&
      other.selectionMode == selectionMode &&
      other.prompt == prompt &&
      other.directModelRef == directModelRef &&
      other.profileId == profileId &&
      other.profileSlug == profileSlug &&
      other.botId == botId &&
      other.runId == runId &&
      other.conversationId == conversationId &&
      other.idempotencyKey == idempotencyKey &&
      other.dryRun == dryRun;

    @override
    int get hashCode =>
        selectionMode.hashCode +
        prompt.hashCode +
        directModelRef.hashCode +
        profileId.hashCode +
        profileSlug.hashCode +
        botId.hashCode +
        runId.hashCode +
        conversationId.hashCode +
        idempotencyKey.hashCode +
        dryRun.hashCode;

  factory JevDecideRequest.fromJson(Map<String, dynamic> json) => _$JevDecideRequestFromJson(json);

  Map<String, dynamic> toJson() => _$JevDecideRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


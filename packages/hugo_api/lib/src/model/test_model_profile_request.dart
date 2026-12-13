//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/prompt_hints.dart';
import 'package:hugo_api/src/model/selection_candidate.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'test_model_profile_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class TestModelProfileRequest {
  /// Returns a new [TestModelProfileRequest] instance.
  TestModelProfileRequest({

     this.profileId,

     this.profileText,

     this.fallbackModelRef,

     this.botId,

    required  this.samplePrompt,

     this.hints,

     this.localCandidates,
  });

  @JsonKey(
    
    name: r'profile_id',
    required: false,
    includeIfNull: false,
  )


  final String? profileId;



  @JsonKey(
    
    name: r'profile_text',
    required: false,
    includeIfNull: false,
  )


  final String? profileText;



  @JsonKey(
    
    name: r'fallback_model_ref',
    required: false,
    includeIfNull: false,
  )


  final String? fallbackModelRef;



  @JsonKey(
    
    name: r'bot_id',
    required: false,
    includeIfNull: false,
  )


  final String? botId;



  @JsonKey(
    
    name: r'sample_prompt',
    required: true,
    includeIfNull: false,
  )


  final String samplePrompt;



  @JsonKey(
    
    name: r'hints',
    required: false,
    includeIfNull: false,
  )


  final PromptHints? hints;



  @JsonKey(
    
    name: r'local_candidates',
    required: false,
    includeIfNull: false,
  )


  final List<SelectionCandidate>? localCandidates;





    @override
    bool operator ==(Object other) => identical(this, other) || other is TestModelProfileRequest &&
      other.profileId == profileId &&
      other.profileText == profileText &&
      other.fallbackModelRef == fallbackModelRef &&
      other.botId == botId &&
      other.samplePrompt == samplePrompt &&
      other.hints == hints &&
      other.localCandidates == localCandidates;

    @override
    int get hashCode =>
        profileId.hashCode +
        profileText.hashCode +
        fallbackModelRef.hashCode +
        botId.hashCode +
        samplePrompt.hashCode +
        hints.hashCode +
        localCandidates.hashCode;

  factory TestModelProfileRequest.fromJson(Map<String, dynamic> json) => _$TestModelProfileRequestFromJson(json);

  Map<String, dynamic> toJson() => _$TestModelProfileRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


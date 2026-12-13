//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'usage_token_counts.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class UsageTokenCounts {
  /// Returns a new [UsageTokenCounts] instance.
  UsageTokenCounts({

    required  this.inputTokens,

    required  this.uncachedInputTokens,

    required  this.cacheReadTokens,

    required  this.cacheWriteTokens,

    required  this.outputTokens,

    required  this.reasoningTokens,

    required  this.totalTokens,

     this.embeddingTokens,
  });

  @JsonKey(
    
    name: r'input_tokens',
    required: true,
    includeIfNull: false,
  )


  final int inputTokens;



  @JsonKey(
    
    name: r'uncached_input_tokens',
    required: true,
    includeIfNull: false,
  )


  final int uncachedInputTokens;



  @JsonKey(
    
    name: r'cache_read_tokens',
    required: true,
    includeIfNull: false,
  )


  final int cacheReadTokens;



  @JsonKey(
    
    name: r'cache_write_tokens',
    required: true,
    includeIfNull: false,
  )


  final int cacheWriteTokens;



  @JsonKey(
    
    name: r'output_tokens',
    required: true,
    includeIfNull: false,
  )


  final int outputTokens;



  @JsonKey(
    
    name: r'reasoning_tokens',
    required: true,
    includeIfNull: false,
  )


  final int reasoningTokens;



  @JsonKey(
    
    name: r'total_tokens',
    required: true,
    includeIfNull: false,
  )


  final int totalTokens;



  @JsonKey(
    
    name: r'embedding_tokens',
    required: false,
    includeIfNull: false,
  )


  final int? embeddingTokens;





    @override
    bool operator ==(Object other) => identical(this, other) || other is UsageTokenCounts &&
      other.inputTokens == inputTokens &&
      other.uncachedInputTokens == uncachedInputTokens &&
      other.cacheReadTokens == cacheReadTokens &&
      other.cacheWriteTokens == cacheWriteTokens &&
      other.outputTokens == outputTokens &&
      other.reasoningTokens == reasoningTokens &&
      other.totalTokens == totalTokens &&
      other.embeddingTokens == embeddingTokens;

    @override
    int get hashCode =>
        inputTokens.hashCode +
        uncachedInputTokens.hashCode +
        cacheReadTokens.hashCode +
        cacheWriteTokens.hashCode +
        outputTokens.hashCode +
        reasoningTokens.hashCode +
        totalTokens.hashCode +
        embeddingTokens.hashCode;

  factory UsageTokenCounts.fromJson(Map<String, dynamic> json) => _$UsageTokenCountsFromJson(json);

  Map<String, dynamic> toJson() => _$UsageTokenCountsToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


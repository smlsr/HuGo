//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/oidc_provider.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'oidc_provider_activation_result.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class OidcProviderActivationResult {
  /// Returns a new [OidcProviderActivationResult] instance.
  OidcProviderActivationResult({

    required  this.provider,

    required  this.deactivatedIds,
  });

  @JsonKey(
    
    name: r'provider',
    required: true,
    includeIfNull: false,
  )


  final OidcProvider provider;



      /// ULIDs of previously active OIDC providers atomically deactivated in the same transaction.
  @JsonKey(
    
    name: r'deactivated_ids',
    required: true,
    includeIfNull: false,
  )


  final List<String> deactivatedIds;





    @override
    bool operator ==(Object other) => identical(this, other) || other is OidcProviderActivationResult &&
      other.provider == provider &&
      other.deactivatedIds == deactivatedIds;

    @override
    int get hashCode =>
        provider.hashCode +
        deactivatedIds.hashCode;

  factory OidcProviderActivationResult.fromJson(Map<String, dynamic> json) => _$OidcProviderActivationResultFromJson(json);

  Map<String, dynamic> toJson() => _$OidcProviderActivationResultToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


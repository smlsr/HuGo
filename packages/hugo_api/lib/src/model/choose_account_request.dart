//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'choose_account_request.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ChooseAccountRequest {
  /// Returns a new [ChooseAccountRequest] instance.
  ChooseAccountRequest({

     this.chooserTicket,

     this.accountId,
  });

      /// Signed 5-minute EdDSA chooser ticket returned by `login` or `ssoCallback`. When omitted, falls back to the `hugo_chooser` HttpOnly cookie.
  @JsonKey(
    
    name: r'chooser_ticket',
    required: false,
    includeIfNull: false,
  )


  final String? chooserTicket;



      /// Target tenant account ULID or slug listed in the signed chooser ticket.
  @JsonKey(
    
    name: r'account_id',
    required: false,
    includeIfNull: false,
  )


  final String? accountId;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ChooseAccountRequest &&
      other.chooserTicket == chooserTicket &&
      other.accountId == accountId;

    @override
    int get hashCode =>
        chooserTicket.hashCode +
        accountId.hashCode;

  factory ChooseAccountRequest.fromJson(Map<String, dynamic> json) => _$ChooseAccountRequestFromJson(json);

  Map<String, dynamic> toJson() => _$ChooseAccountRequestToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


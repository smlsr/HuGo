//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

// ignore_for_file: unused_element
import 'package:hugo_api/src/model/price_list_entry.dart';
import 'package:copy_with_extension/copy_with_extension.dart';
import 'package:json_annotation/json_annotation.dart';

part 'list_price_list200_response.g.dart';


@CopyWith()
@JsonSerializable(
  checked: true,
  createToJson: true,
  disallowUnrecognizedKeys: false,
  explicitToJson: true,
)
class ListPriceList200Response {
  /// Returns a new [ListPriceList200Response] instance.
  ListPriceList200Response({

    required  this.items,
  });

  @JsonKey(
    
    name: r'items',
    required: true,
    includeIfNull: false,
  )


  final List<PriceListEntry> items;





    @override
    bool operator ==(Object other) => identical(this, other) || other is ListPriceList200Response &&
      other.items == items;

    @override
    int get hashCode =>
        items.hashCode;

  factory ListPriceList200Response.fromJson(Map<String, dynamic> json) => _$ListPriceList200ResponseFromJson(json);

  Map<String, dynamic> toJson() => _$ListPriceList200ResponseToJson(this);

  @override
  String toString() {
    return toJson().toString();
  }

}


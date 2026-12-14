//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/entitlement_usage_trends_response.dart';
import 'package:hugo_api/src/model/entitlements.dart';
import 'package:hugo_api/src/model/problem.dart';
import 'package:hugo_api/src/model/put_entitlement_overrides_request.dart';
import 'package:hugo_api/src/model/update_org_limits_request.dart';

class EntitlementsApi {

  final Dio _dio;

  const EntitlementsApi(this._dio);

  /// Get organization usage charts, member breakdown, and period trends
  /// Returns daily token/cost/run series, per-member utilization breakdown against Per-Member Limits, and period-over-period trend deltas (&#x60;+X%&#x60;/&#x60;-X%&#x60;) for the Team / Org Plan &amp; Limits screen (CR-035).  - Enforced by Casbin (&#x60;x-authz: {obj: entitlement, act: read}&#x60;). 
  ///
  /// Parameters:
  /// * [days] - Trailing UTC day window (`7`, `14`, or `30`; default `14`).
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [EntitlementUsageTrendsResponse] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<EntitlementUsageTrendsResponse>> getEntitlementUsageTrends({ 
    int? days = 14,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/entitlements/usage-trends';
    final _options = Options(
      method: r'GET',
      headers: <String, dynamic>{
        ...?headers,
      },
      extra: <String, dynamic>{
        'secure': <Map<String, String>>[
          {
            'type': 'http',
            'scheme': 'bearer',
            'name': 'apiKey',
          },{
            'type': 'http',
            'scheme': 'bearer',
            'name': 'session',
          },
        ],
        ...?extra,
      },
      validateStatus: validateStatus,
    );

    final _queryParameters = <String, dynamic>{
      if (days != null) r'days': days,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    EntitlementUsageTrendsResponse? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<EntitlementUsageTrendsResponse, EntitlementUsageTrendsResponse>(rawData, 'EntitlementUsageTrendsResponse', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<EntitlementUsageTrendsResponse>(
      data: _responseData,
      headers: _response.headers,
      isRedirect: _response.isRedirect,
      requestOptions: _response.requestOptions,
      redirects: _response.redirects,
      statusCode: _response.statusCode,
      statusMessage: _response.statusMessage,
      extra: _response.extra,
    );
  }

  /// Get entitlements
  /// Returns the authenticated account&#39;s resolved plan entitlements (plan defaults merged with active operator overrides), organization per-member sub-allocations, and current resource usage (bots, managed and own-provider companions, local Docker computers, always-on companions, monthly included cloud computer hours, max routines per bot, and monthly cloud inference credit used).  - Enforced by the shared Casbin enforcer (&#x60;x-authz: {obj: entitlement, act: read}&#x60;)   in domain &#x60;acct:&lt;account_id&gt;&#x60;. - Unauthenticated callers receive &#x60;401 invalid_credentials&#x60;; callers without   &#x60;entitlement:read&#x60; (such as &#x60;approver&#x60;) receive &#x60;403 forbidden&#x60;; callers   addressing another tenant&#39;s account receive &#x60;404 not_found&#x60; without leaking   existence. 
  ///
  /// Parameters:
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Entitlements] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Entitlements>> getEntitlements({ 
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/entitlements';
    final _options = Options(
      method: r'GET',
      headers: <String, dynamic>{
        ...?headers,
      },
      extra: <String, dynamic>{
        'secure': <Map<String, String>>[
          {
            'type': 'http',
            'scheme': 'bearer',
            'name': 'apiKey',
          },{
            'type': 'http',
            'scheme': 'bearer',
            'name': 'session',
          },
        ],
        ...?extra,
      },
      validateStatus: validateStatus,
    );

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    Entitlements? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Entitlements, Entitlements>(rawData, 'Entitlements', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Entitlements>(
      data: _responseData,
      headers: _response.headers,
      isRedirect: _response.isRedirect,
      requestOptions: _response.requestOptions,
      redirects: _response.redirects,
      statusCode: _response.statusCode,
      statusMessage: _response.statusMessage,
      extra: _response.extra,
    );
  }

  /// Put entitlement overrides
  /// Sets or clears operator entitlement overrides (and optional organization per-member sub-allocations) for a target account, recording the mandatory audit &#x60;reason&#x60; and operator principal on every persisted row in &#x60;account_entitlement_overrides&#x60;.  - Enforced by the shared Casbin enforcer (&#x60;x-authz: {obj: platform, act: admin}&#x60;).   Non-operator callers in the same account receive &#x60;403 forbidden&#x60;; callers   addressing another account without platform admin receive &#x60;404 not_found&#x60;. - Missing or blank &#x60;reason&#x60;, unknown override keys, or invalid override values   are rejected with &#x60;422 validation_failed&#x60;. 
  ///
  /// Parameters:
  /// * [accountId] - Target tenant account ULID (or slug).
  /// * [putEntitlementOverridesRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Entitlements] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Entitlements>> putEntitlementOverrides({ 
    required String accountId,
    required PutEntitlementOverridesRequest putEntitlementOverridesRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/admin/accounts/{accountId}/entitlement-overrides'.replaceAll('{' r'accountId' '}', Uri.encodeComponent(accountId.toString()),);
    final _options = Options(
      method: r'PUT',
      headers: <String, dynamic>{
        if (idempotencyKey != null) r'Idempotency-Key': idempotencyKey,
        ...?headers,
      },
      extra: <String, dynamic>{
        'secure': <Map<String, String>>[
          {
            'type': 'http',
            'scheme': 'bearer',
            'name': 'apiKey',
          },{
            'type': 'http',
            'scheme': 'bearer',
            'name': 'session',
          },
        ],
        ...?extra,
      },
      contentType: 'application/json',
      validateStatus: validateStatus,
    );

    dynamic _bodyData;

    try {
      _bodyData = jsonEncode(putEntitlementOverridesRequest);

    } catch(error, stackTrace) {
      throw DioException(
         requestOptions: _options.compose(
          _dio.options,
          _path,
        ),
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    final _response = await _dio.request<Object>(
      _path,
      data: _bodyData,
      options: _options,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    Entitlements? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Entitlements, Entitlements>(rawData, 'Entitlements', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Entitlements>(
      data: _responseData,
      headers: _response.headers,
      isRedirect: _response.isRedirect,
      requestOptions: _response.requestOptions,
      redirects: _response.redirects,
      statusCode: _response.statusCode,
      statusMessage: _response.statusMessage,
      extra: _response.extra,
    );
  }

  /// Configure org per-member and aggregate team limits
  /// Updates the active organization&#39;s Per-Member Limits and Aggregate Team Limits configuration (including enable/disable toggles and numeric caps) persisted under &#x60;account_entitlement_overrides&#x60; and returns the updated resolved &#x60;Entitlements&#x60; payload (CR-035).  - Enforced by Casbin (&#x60;x-authz: {obj: billing, act: admin}&#x60;). 
  ///
  /// Parameters:
  /// * [updateOrgLimitsRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Entitlements] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Entitlements>> updateOrgLimits({ 
    required UpdateOrgLimitsRequest updateOrgLimitsRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/entitlements/limits';
    final _options = Options(
      method: r'PUT',
      headers: <String, dynamic>{
        if (idempotencyKey != null) r'Idempotency-Key': idempotencyKey,
        ...?headers,
      },
      extra: <String, dynamic>{
        'secure': <Map<String, String>>[
          {
            'type': 'http',
            'scheme': 'bearer',
            'name': 'apiKey',
          },{
            'type': 'http',
            'scheme': 'bearer',
            'name': 'session',
          },
        ],
        ...?extra,
      },
      contentType: 'application/json',
      validateStatus: validateStatus,
    );

    dynamic _bodyData;

    try {
      _bodyData = jsonEncode(updateOrgLimitsRequest);

    } catch(error, stackTrace) {
      throw DioException(
         requestOptions: _options.compose(
          _dio.options,
          _path,
        ),
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    final _response = await _dio.request<Object>(
      _path,
      data: _bodyData,
      options: _options,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    Entitlements? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Entitlements, Entitlements>(rawData, 'Entitlements', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Entitlements>(
      data: _responseData,
      headers: _response.headers,
      isRedirect: _response.isRedirect,
      requestOptions: _response.requestOptions,
      redirects: _response.redirects,
      statusCode: _response.statusCode,
      statusMessage: _response.statusMessage,
      extra: _response.extra,
    );
  }

}

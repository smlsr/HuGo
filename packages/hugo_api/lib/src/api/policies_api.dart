//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/list_policy_rules200_response.dart';
import 'package:hugo_api/src/model/policy_rules_put_input.dart';
import 'package:hugo_api/src/model/policy_rules_put_result.dart';
import 'package:hugo_api/src/model/policy_test_input.dart';
import 'package:hugo_api/src/model/policy_test_result.dart';
import 'package:hugo_api/src/model/problem.dart';

class PoliciesApi {

  final Dio _dio;

  const PoliciesApi(this._dio);

  /// List policy rules
  /// Returns cursor-paginated policy rules scoped to the authenticated caller&#39;s active tenant account from the cloud database copy (works offline while paired bots are disconnected).  - Enforced by the shared Casbin enforcer (&#x60;x-authz: {obj: policy, act: read}&#x60;). - Supports optional filtering by &#x60;scope&#x60;, &#x60;rule_id&#x60;, &#x60;then&#x60;, and   &#x60;granted_on_kind_card&#x60;. 
  ///
  /// Parameters:
  /// * [cursor] 
  /// * [limit] 
  /// * [scope] - Filter policy rules by canonical scope (`org`, `user`, `conversation`, `plugin`, or `default`).
  /// * [ruleId] - Filter policy rules by exact `rule_id`.
  /// * [then] - Filter policy rules by decision outcome (`allow`, `ask`, `block`, or `deny`).
  /// * [grantedOnKindCard] - Filter policy rules by whether they were granted on an always-ask action-kind card.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [ListPolicyRules200Response] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ListPolicyRules200Response>> listPolicyRules({ 
    String? cursor,
    int? limit = 50,
    String? scope,
    String? ruleId,
    String? then,
    bool? grantedOnKindCard,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/policies';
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
      if (cursor != null) r'cursor': cursor,
      if (limit != null) r'limit': limit,
      if (scope != null) r'scope': scope,
      if (ruleId != null) r'rule_id': ruleId,
      if (then != null) r'then': then,
      if (grantedOnKindCard != null) r'granted_on_kind_card': grantedOnKindCard,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    ListPolicyRules200Response? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ListPolicyRules200Response, ListPolicyRules200Response>(rawData, 'ListPolicyRules200Response', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ListPolicyRules200Response>(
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

  /// Put policy rules
  /// Validates CEL expressions, persists one or more policy rules in the cloud database copy with optimistic version checks, records a hash-chained audit entry, and enqueues ordered &#x60;policy.put&#x60; commands to paired bot devices (queued when devices are offline, per &#x60;DOMAIN-FLOWS.md&#x60; F4).  - Enforced by the shared Casbin enforcer (&#x60;x-authz: {obj: policy, act: admin}&#x60;). - Supports &#x60;Idempotency-Key&#x60; for safe retries. - Invalid scopes, outcomes, ULIDs, or CEL syntax return &#x60;422 application/problem+json&#x60;   with an RFC 6901 JSON &#x60;pointer&#x60; to the offending field. 
  ///
  /// Parameters:
  /// * [policyRulesPutInput] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PolicyRulesPutResult] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PolicyRulesPutResult>> putPolicyRules({ 
    required PolicyRulesPutInput policyRulesPutInput,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/policies';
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
      _bodyData = jsonEncode(policyRulesPutInput);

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

    PolicyRulesPutResult? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PolicyRulesPutResult, PolicyRulesPutResult>(rawData, 'PolicyRulesPutResult', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PolicyRulesPutResult>(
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

  /// Test policy rules
  /// Evaluates a sample action against the account&#39;s persisted policy rules and/or candidate draft rules through the five-step policy engine without mutating persisted rules. Optionally forwards live evaluation through the device tunnel when &#x60;forward: true&#x60; and &#x60;device_id&#x60; are supplied (returning &#x60;503 bot_offline&#x60; if the device is disconnected).  - Enforced by the shared Casbin enforcer (&#x60;x-authz: {obj: policy, act: admin}&#x60;). - Invalid CEL expressions, scopes, outcomes, or action fields return   &#x60;422 application/problem+json&#x60; with a JSON &#x60;pointer&#x60; to the field. 
  ///
  /// Parameters:
  /// * [policyTestInput] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PolicyTestResult] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PolicyTestResult>> testPolicyRules({ 
    required PolicyTestInput policyTestInput,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/policies/test';
    final _options = Options(
      method: r'POST',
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
      _bodyData = jsonEncode(policyTestInput);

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

    PolicyTestResult? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PolicyTestResult, PolicyTestResult>(rawData, 'PolicyTestResult', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PolicyTestResult>(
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

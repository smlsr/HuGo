//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/oidc_provider.dart';
import 'package:hugo_api/src/model/oidc_provider_activation_result.dart';
import 'package:hugo_api/src/model/oidc_provider_create_request.dart';
import 'package:hugo_api/src/model/oidc_provider_list.dart';
import 'package:hugo_api/src/model/oidc_provider_test_result.dart';
import 'package:hugo_api/src/model/oidc_provider_update_request.dart';
import 'package:hugo_api/src/model/problem.dart';

class OidcApi {

  final Dio _dio;

  const OidcApi(this._dio);

  /// Set one OIDC identity provider as the sole active IdP for the org
  /// Atomically activates the specified OIDC provider and deactivates any previously active OIDC provider for the caller&#39;s active organization, enforcing the CR-035 single-active-IdP-per-organization invariant.  - Enforced by Casbin (&#x60;x-authz: {obj: oidc_provider, act: admin}&#x60;). - Addressing another tenant&#39;s provider returns &#x60;404 not_found&#x60; with an email-free refusal audit row. 
  ///
  /// Parameters:
  /// * [providerId] - Target OIDC provider ULID.
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [OidcProviderActivationResult] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<OidcProviderActivationResult>> activateOidcProvider({ 
    required String providerId,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/oidc-providers/{providerId}/activate'.replaceAll('{' r'providerId' '}', Uri.encodeComponent(providerId.toString()),);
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
      validateStatus: validateStatus,
    );

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    OidcProviderActivationResult? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<OidcProviderActivationResult, OidcProviderActivationResult>(rawData, 'OidcProviderActivationResult', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<OidcProviderActivationResult>(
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

  /// Create oidc provider
  /// Creates an OIDC identity provider for the authenticated caller&#39;s active tenant account.  - Normalizes and validates fields via &#x60;ssokit/provider&#x60; (&#x60;Normalize&#x60; and   &#x60;Validate&#x60;), returning &#x60;422 validation_failed&#x60; with a JSON &#x60;pointer&#x60; on   invalid fields. - Accepts only write-only &#x60;secret_ref&#x60; references (&#x60;env:&#x60;, &#x60;gsm:&#x60;, or   &#x60;keychain:&#x60; scheme) or empty for public PKCE clients; raw client secrets   are rejected with &#x60;422&#x60; and never echoed or logged. - Enforces at most one enabled provider per &#x60;idp&#x60; slug per tenant (&#x60;409   conflict&#x60; on duplicate enabled &#x60;idp&#x60;). - Enforced by Casbin (&#x60;x-authz: {obj: oidc_provider, act: admin}&#x60;). 
  ///
  /// Parameters:
  /// * [oidcProviderCreateRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [OidcProvider] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<OidcProvider>> createOidcProvider({ 
    required OidcProviderCreateRequest oidcProviderCreateRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/oidc-providers';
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
      _bodyData = jsonEncode(oidcProviderCreateRequest);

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

    OidcProvider? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<OidcProvider, OidcProvider>(rawData, 'OidcProvider', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<OidcProvider>(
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

  /// List oidc providers
  /// Lists OIDC identity providers configured for the authenticated caller&#39;s active tenant account (&#x60;acct:&lt;account_id&gt;&#x60;), ordered deterministically by ULID with cursor pagination (&#x60;cursor&#x60;, &#x60;limit&#x60;).  - Enforced by Casbin (&#x60;x-authz: {obj: oidc_provider, act: admin}&#x60;). - Responses project onto &#x60;OidcProvider&#x60; and never include &#x60;secret_ref&#x60;,   client secrets, or &#x60;account_id&#x60;. 
  ///
  /// Parameters:
  /// * [cursor] 
  /// * [limit] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [OidcProviderList] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<OidcProviderList>> listOidcProviders({ 
    String? cursor,
    int? limit = 50,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/oidc-providers';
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
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    OidcProviderList? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<OidcProviderList, OidcProviderList>(rawData, 'OidcProviderList', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<OidcProviderList>(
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

  /// Test oidc provider
  /// Probes the stored OIDC provider&#39;s issuer discovery document (&#x60;/.well-known/openid-configuration&#x60;) and JWKS endpoint (&#x60;jwks_uri&#x60;) using &#x60;ssokit/oidc.ProbeIssuer&#x60;, strictly bounded to a 5-second timeout.  - Returns &#x60;200 OK&#x60; with &#x60;OidcProviderTestResult&#x60; (&#x60;reachable: true&#x60;,   &#x60;discovery_reachable: true&#x60;, &#x60;jwks_reachable: true&#x60;) when both discovery   and JWKS succeed within the timeout. - Returns &#x60;503 upstream_unavailable&#x60; (&#x60;application/problem+json&#x60;) when the   issuer times out, is unreachable, or serves invalid discovery/JWKS. - Addressing a missing or cross-tenant provider returns &#x60;404 not_found&#x60;   with an email-free refusal audit row. - Enforced by Casbin (&#x60;x-authz: {obj: oidc_provider, act: admin}&#x60;). 
  ///
  /// Parameters:
  /// * [providerId] 
  /// * [idempotencyKey] 
  /// * [requestBody] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [OidcProviderTestResult] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<OidcProviderTestResult>> testOidcProvider({ 
    required String providerId,
    String? idempotencyKey,
    Map<String, Object?>? requestBody,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/oidc-providers/{providerId}:test'.replaceAll('{' r'providerId' '}', Uri.encodeComponent(providerId.toString()),);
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
      _bodyData = jsonEncode(requestBody);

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

    OidcProviderTestResult? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<OidcProviderTestResult, OidcProviderTestResult>(rawData, 'OidcProviderTestResult', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<OidcProviderTestResult>(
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

  /// Update oidc provider
  /// Partially updates an existing OIDC identity provider belonging to the authenticated caller&#39;s active tenant account.  - Addressing a missing provider or a provider belonging to another tenant   returns &#x60;404 not_found&#x60; without leaking existence and writes an   email-free refusal audit row. - Normalizes and validates merged fields via &#x60;ssokit/provider&#x60; (&#x60;422&#x60;   with JSON pointer on failure) and never returns or logs &#x60;secret_ref&#x60; or   client secrets. - Enforced by Casbin (&#x60;x-authz: {obj: oidc_provider, act: admin}&#x60;). 
  ///
  /// Parameters:
  /// * [providerId] 
  /// * [oidcProviderUpdateRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [OidcProvider] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<OidcProvider>> updateOidcProvider({ 
    required String providerId,
    required OidcProviderUpdateRequest oidcProviderUpdateRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/oidc-providers/{providerId}'.replaceAll('{' r'providerId' '}', Uri.encodeComponent(providerId.toString()),);
    final _options = Options(
      method: r'PATCH',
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
      _bodyData = jsonEncode(oidcProviderUpdateRequest);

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

    OidcProvider? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<OidcProvider, OidcProvider>(rawData, 'OidcProvider', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<OidcProvider>(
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

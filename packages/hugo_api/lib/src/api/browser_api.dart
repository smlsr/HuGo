//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/browser_backend.dart';
import 'package:hugo_api/src/model/browser_backend_health_state.dart';
import 'package:hugo_api/src/model/browser_backend_kind.dart';
import 'package:hugo_api/src/model/browser_backend_test_result.dart';
import 'package:hugo_api/src/model/browser_routing_policy.dart';
import 'package:hugo_api/src/model/browser_routing_preview_request.dart';
import 'package:hugo_api/src/model/browser_routing_preview_response.dart';
import 'package:hugo_api/src/model/browser_runs_on.dart';
import 'package:hugo_api/src/model/create_browser_backend_request.dart';
import 'package:hugo_api/src/model/list_browser_backends200_response.dart';
import 'package:hugo_api/src/model/problem.dart';
import 'package:hugo_api/src/model/put_browser_routing_request.dart';
import 'package:hugo_api/src/model/update_browser_backend_request.dart';

class BrowserApi {

  final Dio _dio;

  const BrowserApi(this._dio);

  /// Create browser backend
  /// Creates a tenant-scoped Browser MCP backend configuration (&#x60;browser_backends&#x60;), envelope-encrypting optional write-only BYOK &#x60;secret&#x60; material via KMS (&#x60;KMS_KEY_TOKENS&#x60;) without ever returning plaintext secrets. Appends an &#x60;audit_events&#x60; row on write.  - Enforced by Casbin (&#x60;x-authz: {obj: browser_backend, act: admin}&#x60;). - Rejects non-loopback &#x60;chrome-devtools-mcp&#x60; endpoints or non-&#x60;host&#x60; placement with &#x60;422 validation_failed&#x60;. - Supports &#x60;Idempotency-Key&#x60; replay and &#x60;409 idempotency_key_reuse&#x60;. 
  ///
  /// Parameters:
  /// * [createBrowserBackendRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [BrowserBackend] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<BrowserBackend>> createBrowserBackend({ 
    required CreateBrowserBackendRequest createBrowserBackendRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/browser/backends';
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
      _bodyData = jsonEncode(createBrowserBackendRequest);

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

    BrowserBackend? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<BrowserBackend, BrowserBackend>(rawData, 'BrowserBackend', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<BrowserBackend>(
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

  /// Delete per-bot browser routing override
  /// Removes the per-bot browser routing override so &#x60;botId&#x60; falls back to the org default policy. Appends an &#x60;audit_events&#x60; row. Cross-tenant &#x60;botId&#x60; returns &#x60;404 not_found&#x60;.  - Enforced by Casbin (&#x60;x-authz: {obj: browser_routing, act: write}&#x60;). - Supports &#x60;Idempotency-Key&#x60; replay and &#x60;409 idempotency_key_reuse&#x60;. 
  ///
  /// Parameters:
  /// * [botId] - Bot ULID.
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future]
  /// Throws [DioException] if API call or serialization fails
  Future<Response<void>> deleteBotBrowserRouting({ 
    required String botId,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/bots/{botId}/browser-routing'.replaceAll('{' r'botId' '}', Uri.encodeComponent(botId.toString()),);
    final _options = Options(
      method: r'DELETE',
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

    return _response;
  }

  /// Delete browser backend
  /// Deletes a tenant-scoped Browser MCP backend configuration and appends an &#x60;audit_events&#x60; row. Cross-tenant &#x60;backendId&#x60; returns &#x60;404 not_found&#x60;.  - Enforced by Casbin (&#x60;x-authz: {obj: browser_backend, act: admin}&#x60;). - Supports &#x60;Idempotency-Key&#x60; replay and &#x60;409 idempotency_key_reuse&#x60;. 
  ///
  /// Parameters:
  /// * [backendId] - Browser backend ULID.
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future]
  /// Throws [DioException] if API call or serialization fails
  Future<Response<void>> deleteBrowserBackend({ 
    required String backendId,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/browser/backends/{backendId}'.replaceAll('{' r'backendId' '}', Uri.encodeComponent(backendId.toString()),);
    final _options = Options(
      method: r'DELETE',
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

    return _response;
  }

  /// Get per-bot browser routing override
  /// Returns the per-bot browser routing override policy and rules for &#x60;botId&#x60;, or the effective org default marked with &#x60;inherits_org_default: true&#x60; and &#x60;version: 0&#x60; when no bot override exists. Cross-tenant &#x60;botId&#x60; returns &#x60;404 not_found&#x60;.  - Enforced by Casbin (&#x60;x-authz: {obj: browser_routing, act: read}&#x60;). 
  ///
  /// Parameters:
  /// * [botId] - Bot ULID.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [BrowserRoutingPolicy] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<BrowserRoutingPolicy>> getBotBrowserRouting({ 
    required String botId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/bots/{botId}/browser-routing'.replaceAll('{' r'botId' '}', Uri.encodeComponent(botId.toString()),);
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

    BrowserRoutingPolicy? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<BrowserRoutingPolicy, BrowserRoutingPolicy>(rawData, 'BrowserRoutingPolicy', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<BrowserRoutingPolicy>(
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

  /// Get browser backend
  /// Returns non-secret metadata for a single browser backend owned by the caller&#39;s tenant account. Cross-tenant IDs return &#x60;404 not_found&#x60; without existence leaks.  - Enforced by Casbin (&#x60;x-authz: {obj: browser_backend, act: read}&#x60;). 
  ///
  /// Parameters:
  /// * [backendId] - Browser backend ULID.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [BrowserBackend] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<BrowserBackend>> getBrowserBackend({ 
    required String backendId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/browser/backends/{backendId}'.replaceAll('{' r'backendId' '}', Uri.encodeComponent(backendId.toString()),);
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

    BrowserBackend? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<BrowserBackend, BrowserBackend>(rawData, 'BrowserBackend', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<BrowserBackend>(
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

  /// Get organization default browser routing policy
  /// Returns the tenant account&#39;s organization-default browser routing policy and ordered domain-pattern rules (&#x60;CR-007&#x60;, &#x60;D-046&#x60;). Returns default &#x60;auto&#x60; policy with &#x60;version: 0&#x60; when no policy has been persisted yet.  - Enforced by Casbin (&#x60;x-authz: {obj: browser_routing, act: read}&#x60;). 
  ///
  /// Parameters:
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [BrowserRoutingPolicy] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<BrowserRoutingPolicy>> getOrgBrowserRouting({ 
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/browser/routing';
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

    BrowserRoutingPolicy? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<BrowserRoutingPolicy, BrowserRoutingPolicy>(rawData, 'BrowserRoutingPolicy', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<BrowserRoutingPolicy>(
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

  /// List browser backends
  /// Returns a cursor-paginated list of tenant-scoped Browser MCP backends configured for the caller&#39;s active account (&#x60;CR-007&#x60;, &#x60;D-045&#x60;..&#x60;D-047&#x60;). Never returns encrypted or plaintext BYOK credentials (&#x60;has_secret&#x60; only).  - Enforced by Casbin (&#x60;x-authz: {obj: browser_backend, act: read}&#x60;). - Supports optional exact-match filters (&#x60;kind&#x60;, &#x60;runs_on&#x60;, &#x60;health&#x60;, &#x60;enabled&#x60;, &#x60;name&#x60;). 
  ///
  /// Parameters:
  /// * [cursor] 
  /// * [limit] 
  /// * [kind] - Optional filter on browser backend kind.
  /// * [runsOn] - Optional filter on execution placement.
  /// * [health] - Optional filter on last probed health state.
  /// * [enabled] - Optional filter on enabled flag.
  /// * [name] - Optional exact-match filter on backend display name.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [ListBrowserBackends200Response] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ListBrowserBackends200Response>> listBrowserBackends({ 
    String? cursor,
    int? limit = 50,
    BrowserBackendKind? kind,
    BrowserRunsOn? runsOn,
    BrowserBackendHealthState? health,
    bool? enabled,
    String? name,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/browser/backends';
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
      if (kind != null) r'kind': kind,
      if (runsOn != null) r'runs_on': runsOn,
      if (health != null) r'health': health,
      if (enabled != null) r'enabled': enabled,
      if (name != null) r'name': name,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    ListBrowserBackends200Response? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ListBrowserBackends200Response, ListBrowserBackends200Response>(rawData, 'ListBrowserBackends200Response', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ListBrowserBackends200Response>(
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

  /// Preview browser routing decision for a URL
  /// Evaluates hierarchical org/bot/domain browser routing rules and host online/offline state without mutating state or opening a browser session (&#x60;CR-007&#x60;, &#x60;D-046&#x60;).  - Enforced by Casbin (&#x60;x-authz: {obj: browser_routing, act: read}&#x60;). - Cross-tenant &#x60;bot_id&#x60; returns &#x60;404 not_found&#x60;. 
  ///
  /// Parameters:
  /// * [browserRoutingPreviewRequest] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [BrowserRoutingPreviewResponse] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<BrowserRoutingPreviewResponse>> previewBrowserRouting({ 
    required BrowserRoutingPreviewRequest browserRoutingPreviewRequest,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/browser/routing/preview';
    final _options = Options(
      method: r'POST',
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
      contentType: 'application/json',
      validateStatus: validateStatus,
    );

    dynamic _bodyData;

    try {
      _bodyData = jsonEncode(browserRoutingPreviewRequest);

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

    BrowserRoutingPreviewResponse? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<BrowserRoutingPreviewResponse, BrowserRoutingPreviewResponse>(rawData, 'BrowserRoutingPreviewResponse', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<BrowserRoutingPreviewResponse>(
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

  /// Upsert per-bot browser routing override
  /// Replaces the per-bot browser routing override policy and rules for &#x60;botId&#x60; with optimistic &#x60;version&#x60; checking (&#x60;409 conflict&#x60; on mismatch). Rejects &#x60;local_only&#x60; combined with &#x60;fallback_cloud_stealth&#x60;, private/VPN patterns with &#x60;fallback_cloud_stealth&#x60;, and any rule attempting to weaken an org &#x60;locked: true&#x60; rule (&#x60;422 validation_failed&#x60;). Appends an &#x60;audit_events&#x60; row.  - Enforced by Casbin (&#x60;x-authz: {obj: browser_routing, act: write}&#x60;). - Cross-tenant &#x60;botId&#x60; returns &#x60;404 not_found&#x60;. - Supports &#x60;Idempotency-Key&#x60; replay and &#x60;409 idempotency_key_reuse&#x60;. 
  ///
  /// Parameters:
  /// * [botId] - Bot ULID.
  /// * [putBrowserRoutingRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [BrowserRoutingPolicy] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<BrowserRoutingPolicy>> putBotBrowserRouting({ 
    required String botId,
    required PutBrowserRoutingRequest putBrowserRoutingRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/bots/{botId}/browser-routing'.replaceAll('{' r'botId' '}', Uri.encodeComponent(botId.toString()),);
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
      _bodyData = jsonEncode(putBrowserRoutingRequest);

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

    BrowserRoutingPolicy? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<BrowserRoutingPolicy, BrowserRoutingPolicy>(rawData, 'BrowserRoutingPolicy', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<BrowserRoutingPolicy>(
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

  /// Upsert organization default browser routing policy
  /// Replaces the organization-default browser routing policy and its ordered domain routing rules using optimistic concurrency checking on &#x60;version&#x60; (&#x60;0&#x60; for initial write; current &#x60;version&#x60; for subsequent updates, returning &#x60;409 conflict&#x60; on mismatch). Rejects &#x60;local_only&#x60; or private/VPN patterns combined with &#x60;fallback_cloud_stealth&#x60; (&#x60;422 validation_failed&#x60;). Appends an &#x60;audit_events&#x60; row.  - Enforced by Casbin (&#x60;x-authz: {obj: browser_routing, act: admin}&#x60;). - Supports &#x60;Idempotency-Key&#x60; replay and &#x60;409 idempotency_key_reuse&#x60;. 
  ///
  /// Parameters:
  /// * [putBrowserRoutingRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [BrowserRoutingPolicy] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<BrowserRoutingPolicy>> putOrgBrowserRouting({ 
    required PutBrowserRoutingRequest putBrowserRoutingRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/browser/routing';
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
      _bodyData = jsonEncode(putBrowserRoutingRequest);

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

    BrowserRoutingPolicy? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<BrowserRoutingPolicy, BrowserRoutingPolicy>(rawData, 'BrowserRoutingPolicy', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<BrowserRoutingPolicy>(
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

  /// Test browser backend health
  /// Probes the health of a configured Browser MCP backend, updates &#x60;health&#x60; and &#x60;last_probed_at&#x60; on the persisted record, appends an &#x60;audit_events&#x60; row, and returns non-secret probe diagnostics (never returning API keys or credentials).  - Enforced by Casbin (&#x60;x-authz: {obj: browser_backend, act: write}&#x60;). - Cross-tenant &#x60;backendId&#x60; returns &#x60;404 not_found&#x60;. 
  ///
  /// Parameters:
  /// * [backendId] - Browser backend ULID.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [BrowserBackendTestResult] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<BrowserBackendTestResult>> testBrowserBackend({ 
    required String backendId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/browser/backends/{backendId}/test'.replaceAll('{' r'backendId' '}', Uri.encodeComponent(backendId.toString()),);
    final _options = Options(
      method: r'POST',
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

    BrowserBackendTestResult? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<BrowserBackendTestResult, BrowserBackendTestResult>(rawData, 'BrowserBackendTestResult', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<BrowserBackendTestResult>(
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

  /// Update browser backend
  /// Updates a tenant-scoped Browser MCP backend with optimistic concurrency checking on &#x60;version&#x60; (&#x60;409 conflict&#x60; on mismatch). Optional write-only &#x60;secret&#x60; updates the KMS-encrypted BYOK ciphertext without ever returning plaintext. Appends an &#x60;audit_events&#x60; row on write.  - Enforced by Casbin (&#x60;x-authz: {obj: browser_backend, act: admin}&#x60;). - Cross-tenant &#x60;backendId&#x60; returns &#x60;404 not_found&#x60;. - Supports &#x60;Idempotency-Key&#x60; replay and &#x60;409 idempotency_key_reuse&#x60;. 
  ///
  /// Parameters:
  /// * [backendId] - Browser backend ULID.
  /// * [updateBrowserBackendRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [BrowserBackend] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<BrowserBackend>> updateBrowserBackend({ 
    required String backendId,
    required UpdateBrowserBackendRequest updateBrowserBackendRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/browser/backends/{backendId}'.replaceAll('{' r'backendId' '}', Uri.encodeComponent(backendId.toString()),);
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
      _bodyData = jsonEncode(updateBrowserBackendRequest);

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

    BrowserBackend? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<BrowserBackend, BrowserBackend>(rawData, 'BrowserBackend', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<BrowserBackend>(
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

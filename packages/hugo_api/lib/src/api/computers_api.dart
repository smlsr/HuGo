//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/computer.dart';
import 'package:hugo_api/src/model/list_computers200_response.dart';
import 'package:hugo_api/src/model/problem.dart';

class ComputersApi {

  final Dio _dio;

  const ComputersApi(this._dio);

  /// Create computer
  /// Provisions or registers a named companion computer in the authenticated caller&#39;s account after enforcing Casbin (&#x60;computer:write&#x60;) and account entitlement limits (&#x60;allowed_providers&#x60;, &#x60;allowed_sizes&#x60;, &#x60;max_companions&#x60;, &#x60;max_always_on&#x60;, and per-member sub-allocations).  Request body fields: - &#x60;name&#x60; (string, required, 1..128 chars, unique within account) - &#x60;provider&#x60; (string, required: &#x60;docker&#x60;, &#x60;e2b&#x60;, &#x60;fly&#x60;, or &#x60;host&#x60;) - &#x60;size&#x60; (string, optional, default &#x60;standard&#x60;: &#x60;small&#x60;, &#x60;standard&#x60;, &#x60;large&#x60;) - &#x60;region&#x60; (string, optional) - &#x60;role&#x60; (string, optional, default &#x60;primary&#x60;: &#x60;primary&#x60;, &#x60;additional&#x60;, &#x60;host&#x60;, &#x60;own_provider&#x60;, &#x60;byok_companion&#x60;) - &#x60;always_on&#x60; (boolean, optional, default &#x60;false&#x60;) - &#x60;device_id&#x60; (string, optional ULID of paired device) - &#x60;provider_ref&#x60; (string, optional external provider reference) - &#x60;own_provider&#x60; (boolean, optional, marks BYOK/own-provider companion) - &#x60;image&#x60; (string, optional container/VM image override)  Supports &#x60;Idempotency-Key&#x60; for safe retries. Persists the computer row in the cloud store, provisions via the configured provider when available, writes a hash-chained audit entry, emits &#x60;computer.state&#x60;, and enqueues a &#x60;computer.create&#x60; command to paired bot devices. 
  ///
  /// Parameters:
  /// * [requestBody] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Computer] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Computer>> createComputer({ 
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/computers';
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

    Computer? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Computer, Computer>(rawData, 'Computer', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Computer>(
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

  /// Delete computer
  /// Destroys a companion computer via its configured provider (when present), deletes its row from the cloud store, writes a hash-chained audit entry, emits &#x60;computer.state&#x60; (&#x60;gone&#x60;), and enqueues an ordered &#x60;computer.delete&#x60; command for paired bot devices.  - Enforced by Casbin (&#x60;x-authz: {obj: computer, act: admin}&#x60;). - Cross-tenant or unknown &#x60;computerId&#x60; values return &#x60;404 not_found&#x60;   before permission refusal (&#x60;403&#x60;) to prevent cross-tenant existence leaks. - Supports &#x60;Idempotency-Key&#x60;. 
  ///
  /// Parameters:
  /// * [computerId] - Computer ULID.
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
  Future<Response<void>> deleteComputer({ 
    required String computerId,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/computers/{computerId}'.replaceAll('{' r'computerId' '}', Uri.encodeComponent(computerId.toString()),);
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

  /// Get computer
  /// Returns a single computer scoped to the authenticated caller&#39;s account from the cloud database copy (works offline while paired bot devices are disconnected).  - Enforced by Casbin (&#x60;x-authz: {obj: computer, act: read}&#x60;). - Unknown or cross-tenant &#x60;computerId&#x60; values return &#x60;404 not_found&#x60;   without leaking whether the ID exists in another tenant. 
  ///
  /// Parameters:
  /// * [computerId] - Computer ULID.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Computer] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Computer>> getComputer({ 
    required String computerId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/computers/{computerId}'.replaceAll('{' r'computerId' '}', Uri.encodeComponent(computerId.toString()),);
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

    Computer? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Computer, Computer>(rawData, 'Computer', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Computer>(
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

  /// List computers
  /// Returns cursor-paginated computers scoped to the authenticated caller&#39;s active tenant account from the cloud database copy (works offline while paired bot devices are disconnected).  - Enforced by the shared Casbin enforcer (&#x60;x-authz: {obj: computer, act: read}&#x60;). - Supports opaque cursor pagination with RFC 8288 &#x60;Link&#x60; headers and   optional filtering by &#x60;name&#x60;, &#x60;provider&#x60;, &#x60;state&#x60;, &#x60;role&#x60;, &#x60;region&#x60;,   &#x60;device_id&#x60;, and &#x60;always_on&#x60;. 
  ///
  /// Parameters:
  /// * [cursor] 
  /// * [limit] 
  /// * [name] - Filter computers by exact display name.
  /// * [provider] - Filter computers by provider (`docker`, `e2b`, `fly`, or `host`).
  /// * [state] - Filter computers by lifecycle state (`creating`, `running`, `stopped`, `paused`, `gone`, `error`).
  /// * [role] - Filter computers by computer role (`primary`, `additional`, `host`, `own_provider`, `byok_companion`).
  /// * [region] - Filter computers by deployment region.
  /// * [deviceId] - Filter computers bound to a specific paired device ULID.
  /// * [alwaysOn] - Filter computers by always-on flag (`true` or `false`).
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [ListComputers200Response] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ListComputers200Response>> listComputers({ 
    String? cursor,
    int? limit = 50,
    String? name,
    String? provider,
    String? state,
    String? role,
    String? region,
    String? deviceId,
    bool? alwaysOn,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/computers';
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
      if (name != null) r'name': name,
      if (provider != null) r'provider': provider,
      if (state != null) r'state': state,
      if (role != null) r'role': role,
      if (region != null) r'region': region,
      if (deviceId != null) r'device_id': deviceId,
      if (alwaysOn != null) r'always_on': alwaysOn,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    ListComputers200Response? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ListComputers200Response, ListComputers200Response>(rawData, 'ListComputers200Response', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ListComputers200Response>(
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

  /// Sleep computer
  /// Stops or pauses a running computer (idempotent if already &#x60;stopped&#x60; or &#x60;paused&#x60;). Invokes the configured lifecycle manager / provider or forwards live over the device tunnel, persists &#x60;state &#x3D; stopped&#x60;, emits &#x60;computer.state&#x60;, and writes a hash-chained audit entry.  When the computer is managed by a disconnected paired bot device, enqueues an ordered &#x60;computer.sleep&#x60; command (&#x60;202 Accepted&#x60;) unless &#x60;forward: true&#x60; was explicitly requested (which returns &#x60;503 bot_offline&#x60;). 
  ///
  /// Parameters:
  /// * [computerId] - Computer ULID.
  /// * [requestBody] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Computer] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Computer>> sleepComputer({ 
    required String computerId,
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/computers/{computerId}/sleep'.replaceAll('{' r'computerId' '}', Uri.encodeComponent(computerId.toString()),);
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

    Computer? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Computer, Computer>(rawData, 'Computer', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Computer>(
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

  /// Update computer
  /// Updates mutable attributes of an existing computer (&#x60;name&#x60;, &#x60;size&#x60;, &#x60;region&#x60;, &#x60;role&#x60;, &#x60;always_on&#x60;, &#x60;device_id&#x60;) after verifying tenant ownership (&#x60;404 not_found&#x60; for cross-tenant or unknown IDs before &#x60;403&#x60; or &#x60;422&#x60;), Casbin (&#x60;computer:write&#x60;), and entitlement rules (&#x60;allowed_sizes&#x60; when changing size, &#x60;max_always_on&#x60; when enabling &#x60;always_on&#x60;).  Supports &#x60;Idempotency-Key&#x60;, writes a hash-chained audit entry, notifies the lifecycle manager when &#x60;always_on&#x60; changes, and enqueues an ordered &#x60;computer.update&#x60; command for paired bot devices. 
  ///
  /// Parameters:
  /// * [computerId] - Computer ULID.
  /// * [requestBody] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Computer] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Computer>> updateComputer({ 
    required String computerId,
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/computers/{computerId}'.replaceAll('{' r'computerId' '}', Uri.encodeComponent(computerId.toString()),);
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

    Computer? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Computer, Computer>(rawData, 'Computer', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Computer>(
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

  /// Wake computer
  /// Starts or resumes a stopped/paused computer (idempotent if already &#x60;running&#x60;). Checks monthly included computer hours when applicable, invokes the configured lifecycle manager / provider or forwards live over the device tunnel, persists &#x60;state &#x3D; running&#x60; and &#x60;last_active_at&#x60;, emits &#x60;computer.state&#x60;, and writes a hash-chained audit entry.  When the computer is managed by a disconnected paired bot device, enqueues an ordered &#x60;computer.wake&#x60; command (&#x60;202 Accepted&#x60;) unless &#x60;forward: true&#x60; was explicitly requested (which returns &#x60;503 bot_offline&#x60;). 
  ///
  /// Parameters:
  /// * [computerId] - Computer ULID.
  /// * [requestBody] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Computer] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Computer>> wakeComputer({ 
    required String computerId,
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/computers/{computerId}/wake'.replaceAll('{' r'computerId' '}', Uri.encodeComponent(computerId.toString()),);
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

    Computer? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Computer, Computer>(rawData, 'Computer', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Computer>(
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

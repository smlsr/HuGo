//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/list_installed_plugins200_response.dart';
import 'package:hugo_api/src/model/plugin_install.dart';
import 'package:hugo_api/src/model/problem.dart';

class PluginsApi {

  final Dio _dio;

  const PluginsApi(this._dio);

  /// Get installed plugin
  /// Returns one installed plugin by canonical &#x60;name&#x60; within the caller&#39;s active tenant account. Addressing a plugin installed only in another tenant returns &#x60;404 not_found&#x60; without leaking its existence.  - Enforced by Casbin (&#x60;x-authz: {obj: plugin, act: read}&#x60;). 
  ///
  /// Parameters:
  /// * [name] - Canonical installed plugin name (1-64 lowercase `[a-z0-9.-]`).
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PluginInstall] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PluginInstall>> getInstalledPlugin({ 
    required String name,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/plugins/{name}'.replaceAll('{' r'name' '}', Uri.encodeComponent(name.toString()),);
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

    PluginInstall? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PluginInstall, PluginInstall>(rawData, 'PluginInstall', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PluginInstall>(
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

  /// Install plugin
  /// Installs a signed, human-consented plugin into the caller&#39;s active tenant account and enqueues a durable &#x60;plugin.install&#x60; command to the target bot device when a &#x60;device_id&#x60; is supplied (following &#x60;DOMAIN-FLOWS.md&#x60; F4: config writes persist cloud state and queue a command even when the bot is offline).  Request body fields: - &#x60;name&#x60; (string, required): 1-64 lowercase &#x60;[a-z0-9.-]&#x60;, alphanumeric endpoints, no &#x60;..&#x60;. - &#x60;version&#x60; (string, required): valid SemVer 2.0.0 string. - &#x60;digest&#x60; (string, required): canonical &#x60;sha256:&lt;64-hex&gt;&#x60; bundle digest. - &#x60;publisher&#x60; (string, optional): publisher handle (&lt;&#x3D; 128 chars). - &#x60;signature_ok&#x60; (boolean, required): must be &#x60;true&#x60; (unsigned or unverified bundles are rejected). - &#x60;consent&#x60; (object, required): explicit human consent object with &#x60;granted: true&#x60; and matching &#x60;digest&#x60; when provided. - &#x60;device_id&#x60; (string, optional): target bot device ULID to enqueue a &#x60;plugin.install&#x60; sync command for. - &#x60;source_url&#x60; (string, optional): HTTPS registry or bundle download URL passed to the bot applier.  Supports &#x60;Idempotency-Key&#x60; header for safe retries. Enforced by Casbin (&#x60;x-authz: {obj: plugin, act: admin}&#x60;). 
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
  /// Returns a [Future] containing a [Response] with a [PluginInstall] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PluginInstall>> installPlugin({ 
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/plugins/install';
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

    PluginInstall? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PluginInstall, PluginInstall>(rawData, 'PluginInstall', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PluginInstall>(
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

  /// List installed plugins
  /// Returns a cursor-paginated page of plugins installed in the caller&#39;s active tenant account (&#x60;plugins_installed&#x60;), ordered deterministically by plugin &#x60;name&#x60;.  - Enforced by the shared Casbin enforcer (&#x60;x-authz: {obj: plugin, act: read}&#x60;)   in domain &#x60;acct:&lt;account_id&gt;&#x60;. - Secret values and tenant discriminator columns (&#x60;account_id&#x60;) are never   returned in the projection. 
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
  /// Returns a [Future] containing a [Response] with a [ListInstalledPlugins200Response] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ListInstalledPlugins200Response>> listInstalledPlugins({ 
    String? cursor,
    int? limit = 50,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/plugins';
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

    ListInstalledPlugins200Response? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ListInstalledPlugins200Response, ListInstalledPlugins200Response>(rawData, 'ListInstalledPlugins200Response', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ListInstalledPlugins200Response>(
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

  /// Uninstall plugin
  /// Removes an installed plugin from the caller&#39;s active tenant account and enqueues a &#x60;plugin.uninstall&#x60; command when a target bot device is bound (optional &#x60;X-Hugo-Device-Id&#x60; header or bound device lookup). Addressing a plugin belonging to another tenant returns &#x60;404 not_found&#x60;.  - Supports &#x60;Idempotency-Key&#x60; header for safe retries. - Enforced by Casbin (&#x60;x-authz: {obj: plugin, act: admin}&#x60;). 
  ///
  /// Parameters:
  /// * [name] - Canonical installed plugin name (1-64 lowercase `[a-z0-9.-]`).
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
  Future<Response<void>> uninstallPlugin({ 
    required String name,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/plugins/{name}'.replaceAll('{' r'name' '}', Uri.encodeComponent(name.toString()),);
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

  /// Update plugin
  /// Updates an already-installed plugin in the caller&#39;s active tenant account and enqueues a durable &#x60;plugin.update&#x60; command to the target bot device when a &#x60;device_id&#x60; is supplied. Updates that expand declared permissions or modify skill script SHA-256 digests require fresh human consent bound to the new bundle digest (returning &#x60;422&#x60; with a JSON pointer otherwise).  Request body fields: - &#x60;version&#x60; (string, required): new SemVer 2.0.0 version string. - &#x60;digest&#x60; (string, required): canonical &#x60;sha256:&lt;64-hex&gt;&#x60; digest of the updated bundle. - &#x60;publisher&#x60; (string, optional): publisher handle (defaults to existing publisher when omitted). - &#x60;signature_ok&#x60; (boolean, required): must be &#x60;true&#x60;. - &#x60;consent&#x60; (object, optional unless permissions/scripts expand): fresh human consent object bound to the updated &#x60;digest&#x60;. - &#x60;permissions&#x60; (object, optional): declared permissions of the updated version used to detect permission or script escalation. - &#x60;device_id&#x60; (string, optional): target bot device ULID to enqueue a &#x60;plugin.update&#x60; sync command for. - &#x60;source_url&#x60; (string, optional): HTTPS registry or bundle download URL passed to the bot applier.  - Supports &#x60;Idempotency-Key&#x60; header for safe retries. - Enforced by Casbin (&#x60;x-authz: {obj: plugin, act: admin}&#x60;). 
  ///
  /// Parameters:
  /// * [name] - Canonical installed plugin name (1-64 lowercase `[a-z0-9.-]`).
  /// * [requestBody] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PluginInstall] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PluginInstall>> updatePlugin({ 
    required String name,
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/plugins/{name}/update'.replaceAll('{' r'name' '}', Uri.encodeComponent(name.toString()),);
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

    PluginInstall? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PluginInstall, PluginInstall>(rawData, 'PluginInstall', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PluginInstall>(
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

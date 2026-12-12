//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/problem.dart';
import 'package:hugo_api/src/model/teach_session.dart';

class TeachApi {

  final Dio _dio;

  const TeachApi(this._dio);

  /// Get teach draft
  /// Returns the tenant-scoped teach session metadata and compiled draft (&#x60;SKILL.md&#x60; and &#x60;replay.yaml&#x60;) from the cloud copy.  - Enforced by Casbin (&#x60;x-authz: {obj: teach, act: read}&#x60;) in domain &#x60;acct:&lt;account_id&gt;&#x60;. - Reads are served from cloud storage and continue to work even while the bot is offline (&#x60;DOMAIN-FLOWS.md&#x60; F4). - Cross-tenant or unknown &#x60;sessionId&#x60; returns &#x60;404 not_found&#x60; without leaking existence. 
  ///
  /// Parameters:
  /// * [sessionId] - Canonical ULID of the teach session.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [TeachSession] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<TeachSession>> getTeachDraft({ 
    required String sessionId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/teach/sessions/{sessionId}/draft'.replaceAll('{' r'sessionId' '}', Uri.encodeComponent(sessionId.toString()),);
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

    TeachSession? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<TeachSession, TeachSession>(rawData, 'TeachSession', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<TeachSession>(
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

  /// Save teach draft
  /// Persists a compiled teach draft as a reusable skill (&#x60;skills&#x60; + &#x60;skill_revisions&#x60;), transitions the teach session to &#x60;saved&#x60;, and enqueues a durable &#x60;teach.draft.save&#x60; command for bot-side synchronization (&#x60;DOMAIN-FLOWS.md&#x60; F4 config write: works and queues when the bot is offline).  - Enforced by Casbin (&#x60;x-authz: {obj: teach, act: write}&#x60;) in domain &#x60;acct:&lt;account_id&gt;&#x60;. - Cross-tenant or unknown &#x60;sessionId&#x60; returns &#x60;404 not_found&#x60; without leaking existence. - Accepted JSON body fields:   - &#x60;name&#x60; (string, required, non-empty, &lt;&#x3D; 100 chars, no path separators)   - &#x60;description&#x60; (string, optional, &lt;&#x3D; 1000 chars)   - &#x60;skill_md&#x60; (string, optional override for compiled &#x60;SKILL.md&#x60;, &lt;&#x3D; 65536 bytes)   - &#x60;replay_yaml&#x60; (string, optional override for compiled &#x60;replay.yaml&#x60;, &lt;&#x3D; 65536 bytes)   - &#x60;enabled&#x60; (boolean, optional, default &#x60;true&#x60;)   - &#x60;scope&#x60; (string, optional: &#x60;bot&#x60; | &#x60;account&#x60;, default &#x60;bot&#x60;)   - &#x60;skill_id&#x60; (string, optional 26-char ULID)   - &#x60;device_id&#x60; (string, optional 26-char ULID) 
  ///
  /// Parameters:
  /// * [sessionId] - Canonical ULID of the teach session to save as a skill.
  /// * [requestBody] - Skill metadata and optional edited `SKILL.md` / `replay.yaml` content (`name` required).
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [TeachSession] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<TeachSession>> saveTeachDraft({ 
    required String sessionId,
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/teach/sessions/{sessionId}/save'.replaceAll('{' r'sessionId' '}', Uri.encodeComponent(sessionId.toString()),);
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

    TeachSession? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<TeachSession, TeachSession>(rawData, 'TeachSession', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<TeachSession>(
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

  /// Start teach session
  /// Starts a live teach recording session for a bot (&#x60;status: recording&#x60;, hard 10-minute cap per &#x60;DOMAIN-FLOWS.md&#x60; F6).  - Enforced by Casbin (&#x60;x-authz: {obj: teach, act: write}&#x60;) in domain &#x60;acct:&lt;account_id&gt;&#x60;. - Cross-tenant or unknown &#x60;botId&#x60; returns &#x60;404 not_found&#x60; without leaking existence. - Live teach sessions are forwarded over the device tunnel when a forwarder is configured (&#x60;503 bot_offline&#x60; when the target bot is offline per &#x60;DOMAIN-FLOWS.md&#x60; F4). - Accepted JSON body fields:   - &#x60;goal&#x60; (string, required, non-empty, &lt;&#x3D; 2000 chars)   - &#x60;max_duration_seconds&#x60; (integer, optional, 1..600, default 600)   - &#x60;target_mode&#x60; (string, optional: &#x60;bot_browser&#x60; | &#x60;extension&#x60;, default &#x60;bot_browser&#x60;)   - &#x60;start_url&#x60; (string, optional, valid &#x60;http://&#x60; or &#x60;https://&#x60; URL without embedded credentials)   - &#x60;device_id&#x60; (string, optional, 26-char ULID) 
  ///
  /// Parameters:
  /// * [botId] - Canonical ULID of the bot to teach.
  /// * [requestBody] - Teach session start parameters (`goal` required; optional `max_duration_seconds`, `target_mode`, `start_url`, `device_id`).
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [TeachSession] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<TeachSession>> startTeachSession({ 
    required String botId,
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/bots/{botId}/teach/sessions'.replaceAll('{' r'botId' '}', Uri.encodeComponent(botId.toString()),);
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

    TeachSession? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<TeachSession, TeachSession>(rawData, 'TeachSession', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<TeachSession>(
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

  /// Stop teach session
  /// Stops an active teach recording session and compiles its deterministic &#x60;replay.yaml&#x60; and seven-section &#x60;SKILL.md&#x60; draft (&#x60;recording -&gt; compiling -&gt; drafted&#x60;, or &#x60;expired&#x60; when cancelled or past the 10-minute cap).  - Enforced by Casbin (&#x60;x-authz: {obj: teach, act: write}&#x60;) in domain &#x60;acct:&lt;account_id&gt;&#x60;. - Cross-tenant or unknown &#x60;sessionId&#x60; returns &#x60;404 not_found&#x60; without leaking existence. - Live stop operations are forwarded over the device tunnel when a forwarder is configured (&#x60;503 bot_offline&#x60; when the target bot is offline per &#x60;DOMAIN-FLOWS.md&#x60; F4). - Accepted JSON body fields (all optional):   - &#x60;events&#x60; (array of recorded event objects with &#x60;kind&#x60;, optional &#x60;target&#x60;, &#x60;url&#x60;, &#x60;selector&#x60;, &#x60;label&#x60;, &#x60;text_hint&#x60;)   - &#x60;events_ref&#x60; (string, optional blob reference &lt;&#x3D; 512 chars)   - &#x60;reason&#x60; (string, optional: &#x60;completed&#x60; | &#x60;cancelled&#x60; | &#x60;timeout&#x60;, default &#x60;completed&#x60;)   - &#x60;compile&#x60; (boolean, optional, default &#x60;true&#x60;) 
  ///
  /// Parameters:
  /// * [sessionId] - Canonical ULID of the teach session to stop.
  /// * [requestBody] - Optional stop metadata and recorded teach events (`events`, `events_ref`, `reason`, `compile`).
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [TeachSession] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<TeachSession>> stopTeachSession({ 
    required String sessionId,
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/teach/sessions/{sessionId}/stop'.replaceAll('{' r'sessionId' '}', Uri.encodeComponent(sessionId.toString()),);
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

    TeachSession? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<TeachSession, TeachSession>(rawData, 'TeachSession', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<TeachSession>(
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

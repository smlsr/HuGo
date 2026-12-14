//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/create_byok_key_request.dart';
import 'package:hugo_api/src/model/create_jev_routing_profile_request.dart';
import 'package:hugo_api/src/model/jev_decide_request.dart';
import 'package:hugo_api/src/model/jev_decide_response.dart';
import 'package:hugo_api/src/model/jev_routing_profile.dart';
import 'package:hugo_api/src/model/list_inference_models200_response.dart';
import 'package:hugo_api/src/model/my_jev_routing_config.dart';
import 'package:hugo_api/src/model/problem.dart';
import 'package:hugo_api/src/model/put_team_inference_config_request.dart';
import 'package:hugo_api/src/model/put_team_jev_policy_request.dart';
import 'package:hugo_api/src/model/rotate_byok_key_request.dart';
import 'package:hugo_api/src/model/select_decision.dart';
import 'package:hugo_api/src/model/select_inference_model_request.dart';
import 'package:hugo_api/src/model/team_byok_key.dart';
import 'package:hugo_api/src/model/team_byok_key_list.dart';
import 'package:hugo_api/src/model/team_inference_config.dart';
import 'package:hugo_api/src/model/team_jev_config.dart';
import 'package:hugo_api/src/model/update_jev_routing_profile_request.dart';

class InferenceApi {

  final Dio _dio;

  const InferenceApi(this._dio);

  /// Create chat completion
  /// OpenAI-compatible platform-managed chat completions proxy routed via Bifrost with the caller account&#39;s virtual key. Enforces Casbin (&#x60;inference:use&#x60;), per-account and per-key rate limits, monthly budget and prepaid credit reservation, unbuffered SSE streaming or JSON passthrough, and exact usage settlement even on client disconnect. Rejects tenant BYOK credential injection and &#x60;local:*&#x60; model references.
  ///
  /// Parameters:
  /// * [requestBody] 
  /// * [idempotencyKey] 
  /// * [xHugoCallKind] - Optional usage attribution call kind (`turn`, `router`, `autoreview`, `computer_mode`, `upkeep`, `compaction`, `subagent`).
  /// * [xHugoRun] - Optional run ULID for usage ledger attribution.
  /// * [xHugoRootRun] - Optional root run ULID for subagent attribution.
  /// * [xHugoBot] - Optional bot ULID for budget and usage attribution.
  /// * [xHugoConversation] - Optional conversation ULID for usage attribution and staged selection verification.
  /// * [xHugoSelection] - Optional F22 model selection ULID for usage attribution.
  /// * [xHugoSelectionId] - Optional F22 model selection ULID alias header.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Map<String, Object?>] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Map<String, Object?>>> createChatCompletion({ 
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    String? xHugoCallKind,
    String? xHugoRun,
    String? xHugoRootRun,
    String? xHugoBot,
    String? xHugoConversation,
    String? xHugoSelection,
    String? xHugoSelectionId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/inference/chat/completions';
    final _options = Options(
      method: r'POST',
      headers: <String, dynamic>{
        if (idempotencyKey != null) r'Idempotency-Key': idempotencyKey,
        if (xHugoCallKind != null) r'X-Hugo-Call-Kind': xHugoCallKind,
        if (xHugoRun != null) r'X-Hugo-Run': xHugoRun,
        if (xHugoRootRun != null) r'X-Hugo-Root-Run': xHugoRootRun,
        if (xHugoBot != null) r'X-Hugo-Bot': xHugoBot,
        if (xHugoConversation != null) r'X-Hugo-Conversation': xHugoConversation,
        if (xHugoSelection != null) r'X-Hugo-Selection': xHugoSelection,
        if (xHugoSelectionId != null) r'X-Hugo-Selection-Id': xHugoSelectionId,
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

    Map<String, Object?>? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Map<String, Object?>, Object>(rawData, 'Map<String, Object?>', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Map<String, Object?>>(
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

  /// Create embedding
  /// OpenAI-compatible platform-managed embeddings proxy routed via Bifrost with prepaid credit reservation and exact usage settlement.
  ///
  /// Parameters:
  /// * [requestBody] 
  /// * [idempotencyKey] 
  /// * [xHugoCallKind] - Optional usage attribution call kind.
  /// * [xHugoRun] - Optional run ULID for usage ledger attribution.
  /// * [xHugoRootRun] - Optional root run ULID for subagent attribution.
  /// * [xHugoBot] - Optional bot ULID for budget and usage attribution.
  /// * [xHugoConversation] - Optional conversation ULID for usage attribution.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Map<String, Object?>] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Map<String, Object?>>> createEmbedding({ 
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    String? xHugoCallKind,
    String? xHugoRun,
    String? xHugoRootRun,
    String? xHugoBot,
    String? xHugoConversation,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/inference/embeddings';
    final _options = Options(
      method: r'POST',
      headers: <String, dynamic>{
        if (idempotencyKey != null) r'Idempotency-Key': idempotencyKey,
        if (xHugoCallKind != null) r'X-Hugo-Call-Kind': xHugoCallKind,
        if (xHugoRun != null) r'X-Hugo-Run': xHugoRun,
        if (xHugoRootRun != null) r'X-Hugo-Root-Run': xHugoRootRun,
        if (xHugoBot != null) r'X-Hugo-Bot': xHugoBot,
        if (xHugoConversation != null) r'X-Hugo-Conversation': xHugoConversation,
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

    Map<String, Object?>? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Map<String, Object?>, Object>(rawData, 'Map<String, Object?>', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Map<String, Object?>>(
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

  /// Create an Individual / Personal custom JEV routing profile
  /// Creates a custom JEV routing profile owned by the signed-in user. Always permitted for standalone &#x60;individual&#x60; (&#x60;accounts.kind &#x3D;&#x3D; &#39;personal&#39;&#x60;) users. For Organization members (&#x60;accounts.kind &#x3D;&#x3D; &#39;org&#39;&#x60;), permitted only when the Team&#39;s &#x60;allow_personal_routing_profiles&#x60; policy is enabled; otherwise fails closed with &#x60;403 personal_jev_profiles_disabled_by_team&#x60;.  - Enforced by Casbin (&#x60;x-authz: {obj: user_jev, act: write}&#x60;). 
  ///
  /// Parameters:
  /// * [createJevRoutingProfileRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [JevRoutingProfile] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<JevRoutingProfile>> createMyJevProfile({ 
    required CreateJevRoutingProfileRequest createJevRoutingProfileRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/me/jev/profiles';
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
      _bodyData = jsonEncode(createJevRoutingProfileRequest);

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

    JevRoutingProfile? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<JevRoutingProfile, JevRoutingProfile>(rawData, 'JevRoutingProfile', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<JevRoutingProfile>(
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

  /// Create response
  /// OpenAI Responses API compatible platform-managed inference proxy routed via Bifrost with prepaid credit reservation, SSE or JSON passthrough, and exact usage settlement.
  ///
  /// Parameters:
  /// * [requestBody] 
  /// * [idempotencyKey] 
  /// * [xHugoCallKind] - Optional usage attribution call kind.
  /// * [xHugoRun] - Optional run ULID for usage ledger attribution.
  /// * [xHugoRootRun] - Optional root run ULID for subagent attribution.
  /// * [xHugoBot] - Optional bot ULID for budget and usage attribution.
  /// * [xHugoConversation] - Optional conversation ULID for usage attribution and staged selection verification.
  /// * [xHugoSelection] - Optional F22 model selection ULID for usage attribution.
  /// * [xHugoSelectionId] - Optional F22 model selection ULID alias header.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Map<String, Object?>] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Map<String, Object?>>> createResponse({ 
    required Map<String, Object?> requestBody,
    String? idempotencyKey,
    String? xHugoCallKind,
    String? xHugoRun,
    String? xHugoRootRun,
    String? xHugoBot,
    String? xHugoConversation,
    String? xHugoSelection,
    String? xHugoSelectionId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/inference/responses';
    final _options = Options(
      method: r'POST',
      headers: <String, dynamic>{
        if (idempotencyKey != null) r'Idempotency-Key': idempotencyKey,
        if (xHugoCallKind != null) r'X-Hugo-Call-Kind': xHugoCallKind,
        if (xHugoRun != null) r'X-Hugo-Run': xHugoRun,
        if (xHugoRootRun != null) r'X-Hugo-Root-Run': xHugoRootRun,
        if (xHugoBot != null) r'X-Hugo-Bot': xHugoBot,
        if (xHugoConversation != null) r'X-Hugo-Conversation': xHugoConversation,
        if (xHugoSelection != null) r'X-Hugo-Selection': xHugoSelection,
        if (xHugoSelectionId != null) r'X-Hugo-Selection-Id': xHugoSelectionId,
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

    Map<String, Object?>? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Map<String, Object?>, Object>(rawData, 'Map<String, Object?>', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Map<String, Object?>>(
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

  /// Add a Team/Org BYOK provider key
  /// Seals a write-only Team/Org BYOK provider key with AES-256-GCM envelope encryption and returns metadata and fingerprint only. Never mixes with Platform Bifrost upstream keys.  - Enforced by Casbin (&#x60;x-authz: {obj: team_inference, act: admin}&#x60;). 
  ///
  /// Parameters:
  /// * [createByokKeyRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [TeamByokKey] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<TeamByokKey>> createTeamByokKey({ 
    required CreateByokKeyRequest createByokKeyRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/team/inference/byok-keys';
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
      _bodyData = jsonEncode(createByokKeyRequest);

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

    TeamByokKey? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<TeamByokKey, TeamByokKey>(rawData, 'TeamByokKey', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<TeamByokKey>(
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

  /// Create a Team-specific custom JEV routing profile
  /// Creates a custom JEV routing profile scoped to the caller&#39;s Organization targeting the Team&#39;s enabled HuGo Inference and Team BYOK models.  - Enforced by Casbin (&#x60;x-authz: {obj: team_jev, act: admin}&#x60;). - Standalone &#x60;personal&#x60; accounts fail closed with &#x60;403 team_jev_org_required&#x60;. 
  ///
  /// Parameters:
  /// * [createJevRoutingProfileRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [JevRoutingProfile] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<JevRoutingProfile>> createTeamJevProfile({ 
    required CreateJevRoutingProfileRequest createJevRoutingProfileRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/team/jev/profiles';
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
      _bodyData = jsonEncode(createJevRoutingProfileRequest);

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

    JevRoutingProfile? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<JevRoutingProfile, JevRoutingProfile>(rawData, 'JevRoutingProfile', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<JevRoutingProfile>(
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

  /// Resolve a model via Direct selection (no dip) or JEV Auto / Custom Profile (mandatory dip billing)
  /// Evaluates model selection for an incoming prompt across the caller&#39;s eligible models (&#x60;cloud_bifrost&#x60;, &#x60;team_byok&#x60;, and &#x60;personal_byok&#x60;):  - &#x60;selection_mode &#x3D; \&quot;direct\&quot;&#x60;: bypasses JEV prompt inspection completely   (&#x60;jev_invoked: false&#x60;, &#x60;dip_billed: false&#x60;, &#x60;dip_cost_micros: 0&#x60;). - &#x60;selection_mode &#x3D; \&quot;auto\&quot;&#x60; or &#x60;\&quot;profile\&quot;&#x60;: invokes JEV prompt inspection   and **ALWAYS bills the mandatory JEV dip** (&#x60;price_list&#x60; SKU   &#x60;jev-decision-dip&#x60;, &#x60;usage_ledger&#x60; &#x60;hosted_by &#x3D; \&quot;hugo_cloud\&quot;&#x60;,   &#x60;tags.usage_kind &#x3D; \&quot;jev_dip\&quot;&#x60;) even when the chosen model uses customer   Team BYOK (&#x60;tenant_byok&#x60;) or Personal BYOK (&#x60;personal_byok&#x60;).  - Enforced by Casbin (&#x60;x-authz: {obj: inference, act: use}&#x60;). 
  ///
  /// Parameters:
  /// * [jevDecideRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [JevDecideResponse] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<JevDecideResponse>> decideJevModel({ 
    required JevDecideRequest jevDecideRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/inference/jev/decide';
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
      _bodyData = jsonEncode(jevDecideRequest);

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

    JevDecideResponse? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<JevDecideResponse, JevDecideResponse>(rawData, 'JevDecideResponse', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<JevDecideResponse>(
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

  /// Delete caller&#39;s Individual / Personal JEV routing profile
  /// Deletes a caller-owned personal JEV routing profile. Cross-user or cross-tenant IDs return &#x60;404 Not Found&#x60;. Org members receive &#x60;403&#x60; when &#x60;allow_personal_routing_profiles&#x60; is disabled by their Team/Org Admin.  - Enforced by Casbin (&#x60;x-authz: {obj: user_jev, act: write}&#x60;). 
  ///
  /// Parameters:
  /// * [profileId] - ULID of the caller's personal JEV routing profile.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future]
  /// Throws [DioException] if API call or serialization fails
  Future<Response<void>> deleteMyJevProfile({ 
    required String profileId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/me/jev/profiles/{profileId}'.replaceAll('{' r'profileId' '}', Uri.encodeComponent(profileId.toString()),);
    final _options = Options(
      method: r'DELETE',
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

    return _response;
  }

  /// Delete a Team-specific JEV routing profile
  /// Deletes a custom JEV routing profile owned by the caller&#39;s Organization. Cross-tenant profile IDs return &#x60;404 Not Found&#x60;.  - Enforced by Casbin (&#x60;x-authz: {obj: team_jev, act: admin}&#x60;). 
  ///
  /// Parameters:
  /// * [profileId] - ULID of the Team JEV routing profile.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future]
  /// Throws [DioException] if API call or serialization fails
  Future<Response<void>> deleteTeamJevProfile({ 
    required String profileId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/team/jev/profiles/{profileId}'.replaceAll('{' r'profileId' '}', Uri.encodeComponent(profileId.toString()),);
    final _options = Options(
      method: r'DELETE',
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

    return _response;
  }

  /// Immediately evict a staged prompt for a selection receipt
  /// Immediately deletes the encrypted staged prompt stored under &#x60;selectionId&#x60; (for example after local execution dispatch or user cancellation). Enforces tenant and caller ownership isolation (&#x60;404 not_found&#x60; for cross-tenant receipts). Enforced by Casbin (&#x60;x-authz: {obj: inference, act: use}&#x60;). 
  ///
  /// Parameters:
  /// * [selectionId] - Selection receipt ULID whose staged prompt should be evicted.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future]
  /// Throws [DioException] if API call or serialization fails
  Future<Response<void>> evictStagedSelection({ 
    required String selectionId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/inference/selections/{selectionId}'.replaceAll('{' r'selectionId' '}', Uri.encodeComponent(selectionId.toString()),);
    final _options = Options(
      method: r'DELETE',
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

    return _response;
  }

  /// Get caller&#39;s eligible JEV routing profiles (Platform, Team, Personal) and policy status
  /// Returns all JEV routing profiles eligible for the signed-in user across Platform defaults (filtered by Team policy when in an Org), Team custom profiles, and the caller&#39;s own Personal custom profiles, plus &#x60;can_manage_personal_profiles&#x60; and any Team policy notice.  - Enforced by Casbin (&#x60;x-authz: {obj: user_jev, act: read}&#x60;). 
  ///
  /// Parameters:
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [MyJevRoutingConfig] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<MyJevRoutingConfig>> getMyJevRoutingConfig({ 
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/me/jev';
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

    MyJevRoutingConfig? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<MyJevRoutingConfig, MyJevRoutingConfig>(rawData, 'MyJevRoutingConfig', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<MyJevRoutingConfig>(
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

  /// Get Team/Org inference policy, token status, enabled models, and Team BYOK keys
  /// Returns the Team/Org Admin inference configuration for an organization account (&#x60;accounts.kind &#x3D;&#x3D; &#39;org&#39;&#x60;): Team/Org HuGo Inference Token availability, Team BYOK enablement, monthly allowance, explicit allowlist of models ENABLED by the Team/Org Admin for Org members, and write-only Team BYOK provider key metadata (never plaintext secrets).  - Enforced by Casbin (&#x60;x-authz: {obj: team_inference, act: read}&#x60;). - Standalone &#x60;personal&#x60; accounts fail closed with &#x60;403 team_inference_org_required&#x60;. 
  ///
  /// Parameters:
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [TeamInferenceConfig] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<TeamInferenceConfig>> getTeamInferenceConfig({ 
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/team/inference';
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

    TeamInferenceConfig? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<TeamInferenceConfig, TeamInferenceConfig>(rawData, 'TeamInferenceConfig', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<TeamInferenceConfig>(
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

  /// Get Team/Org JEV routing policy, Platform profile availability, and Team profiles
  /// Returns the Team/Org JEV routing configuration for an Organization account (&#x60;accounts.kind &#x3D;&#x3D; &#39;org&#39;&#x60;): Platform default profiles with Team availability toggles, Team-specific custom routing profiles, and the &#x60;allow_personal_routing_profiles&#x60; toggle governing Org members.  - Enforced by Casbin (&#x60;x-authz: {obj: team_jev, act: read}&#x60;). - Standalone &#x60;personal&#x60; accounts fail closed with &#x60;403 team_jev_org_required&#x60;. 
  ///
  /// Parameters:
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [TeamJevConfig] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<TeamJevConfig>> getTeamJevConfig({ 
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/team/jev';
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

    TeamJevConfig? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<TeamJevConfig, TeamJevConfig>(rawData, 'TeamJevConfig', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<TeamJevConfig>(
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

  /// List inference models
  /// Returns enabled platform-managed HUGO Inference catalog entries from &#x60;price_list&#x60;, including logical aliases (&#x60;hugo/fast&#x60;, &#x60;hugo/smart&#x60;), pinned provider models (including &#x60;xai&#x60;), capabilities, and micro-dollar rates.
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
  /// Returns a [Future] containing a [Response] with a [ListInferenceModels200Response] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ListInferenceModels200Response>> listInferenceModels({ 
    String? cursor,
    int? limit = 50,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/inference/models';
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

    ListInferenceModels200Response? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ListInferenceModels200Response, ListInferenceModels200Response>(rawData, 'ListInferenceModels200Response', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ListInferenceModels200Response>(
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

  /// List Team/Org BYOK provider keys (metadata only)
  /// Lists write-only Team/Org BYOK provider key metadata and fingerprints for an organization account. Team BYOK keys authenticate directly from the bot runtime to the upstream provider and never traverse the Cloud Bifrost Router.  - Enforced by Casbin (&#x60;x-authz: {obj: team_inference, act: read}&#x60;). 
  ///
  /// Parameters:
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [TeamByokKeyList] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<TeamByokKeyList>> listTeamByokKeys({ 
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/team/inference/byok-keys';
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

    TeamByokKeyList? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<TeamByokKeyList, TeamByokKeyList>(rawData, 'TeamByokKeyList', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<TeamByokKeyList>(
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

  /// Update Team/Org inference token, BYOK toggle, budget, and enabled models allowlist
  /// Updates an organization&#39;s Team/Org Token availability, Team BYOK toggle, monthly budget allowance, and the explicit list of models ENABLED by the Team/Org Admin for Org members.  - Enforced by Casbin (&#x60;x-authz: {obj: team_inference, act: admin}&#x60;). - Standalone &#x60;personal&#x60; accounts fail closed with &#x60;403 team_inference_org_required&#x60;. 
  ///
  /// Parameters:
  /// * [putTeamInferenceConfigRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [TeamInferenceConfig] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<TeamInferenceConfig>> putTeamInferenceConfig({ 
    required PutTeamInferenceConfigRequest putTeamInferenceConfigRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/team/inference';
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
      _bodyData = jsonEncode(putTeamInferenceConfigRequest);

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

    TeamInferenceConfig? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<TeamInferenceConfig, TeamInferenceConfig>(rawData, 'TeamInferenceConfig', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<TeamInferenceConfig>(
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

  /// Update Team/Org JEV policy (Platform profile toggles &amp; allow_personal_routing_profiles)
  /// Updates an Organization&#39;s JEV routing governance: which Platform default profiles are enabled for Org members, optional Team default profile, and whether Org members are permitted to create and maintain personal custom JEV routing profiles (&#x60;allow_personal_routing_profiles&#x60;).  - Enforced by Casbin (&#x60;x-authz: {obj: team_jev, act: admin}&#x60;). - Standalone &#x60;personal&#x60; accounts fail closed with &#x60;403 team_jev_org_required&#x60;. 
  ///
  /// Parameters:
  /// * [putTeamJevPolicyRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [TeamJevConfig] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<TeamJevConfig>> putTeamJevPolicy({ 
    required PutTeamJevPolicyRequest putTeamJevPolicyRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/team/jev/policy';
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
      _bodyData = jsonEncode(putTeamJevPolicyRequest);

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

    TeamJevConfig? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<TeamJevConfig, TeamJevConfig>(rawData, 'TeamJevConfig', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<TeamJevConfig>(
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

  /// Revoke a Team/Org BYOK provider key
  /// Revokes a Team/Org BYOK provider key, scrubs its sealed ciphertext at rest, and records an audit event.  - Enforced by Casbin (&#x60;x-authz: {obj: team_inference, act: admin}&#x60;). 
  ///
  /// Parameters:
  /// * [keyId] - ULID of the Team BYOK key.
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [TeamByokKey] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<TeamByokKey>> revokeTeamByokKey({ 
    required String keyId,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/team/inference/byok-keys/{keyId}'.replaceAll('{' r'keyId' '}', Uri.encodeComponent(keyId.toString()),);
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

    TeamByokKey? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<TeamByokKey, TeamByokKey>(rawData, 'TeamByokKey', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<TeamByokKey>(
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

  /// Rotate a Team/Org BYOK provider key
  /// Re-seals an active Team/Org BYOK provider key with a new write-only API key, increments its version, and returns updated metadata without plaintext.  - Enforced by Casbin (&#x60;x-authz: {obj: team_inference, act: admin}&#x60;). 
  ///
  /// Parameters:
  /// * [keyId] - ULID of the Team BYOK key.
  /// * [rotateByokKeyRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [TeamByokKey] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<TeamByokKey>> rotateTeamByokKey({ 
    required String keyId,
    required RotateByokKeyRequest rotateByokKeyRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/team/inference/byok-keys/{keyId}/rotate'.replaceAll('{' r'keyId' '}', Uri.encodeComponent(keyId.toString()),);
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
      _bodyData = jsonEncode(rotateByokKeyRequest);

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

    TeamByokKey? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<TeamByokKey, TeamByokKey>(rawData, 'TeamByokKey', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<TeamByokKey>(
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

  /// Pre-flight model selection and staging for inference clients (F22 Step 1)
  /// Standalone F22 Step 1 endpoint for &#x60;hugo-cli&#x60;, &#x60;hugod&#x60;, and SDK inference clients holding &#x60;inference:use&#x60;. Resolves &#x60;cloud:*&#x60; or &#x60;local:*&#x60; target under the caller&#39;s &#x60;EffectiveModelPolicy&#x60;, optionally stages an encrypted &#x60;prompt_payload&#x60; in Redis, records a &#x60;model_selection_receipts&#x60; row, and emits &#x60;model.selection.resolved&#x60; (never carrying prompt content). 
  ///
  /// Parameters:
  /// * [selectInferenceModelRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [SelectDecision] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<SelectDecision>> selectInferenceModel({ 
    required SelectInferenceModelRequest selectInferenceModelRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/inference/select';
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
      _bodyData = jsonEncode(selectInferenceModelRequest);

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

    SelectDecision? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<SelectDecision, SelectDecision>(rawData, 'SelectDecision', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<SelectDecision>(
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

  /// Update caller&#39;s Individual / Personal JEV routing profile
  /// Updates a caller-owned personal JEV routing profile. Cross-user or cross-tenant IDs return &#x60;404 Not Found&#x60;. Org members receive &#x60;403&#x60; when &#x60;allow_personal_routing_profiles&#x60; is disabled by their Team/Org Admin.  - Enforced by Casbin (&#x60;x-authz: {obj: user_jev, act: write}&#x60;). 
  ///
  /// Parameters:
  /// * [profileId] - ULID of the caller's personal JEV routing profile.
  /// * [updateJevRoutingProfileRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [JevRoutingProfile] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<JevRoutingProfile>> updateMyJevProfile({ 
    required String profileId,
    required UpdateJevRoutingProfileRequest updateJevRoutingProfileRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/me/jev/profiles/{profileId}'.replaceAll('{' r'profileId' '}', Uri.encodeComponent(profileId.toString()),);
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
      _bodyData = jsonEncode(updateJevRoutingProfileRequest);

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

    JevRoutingProfile? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<JevRoutingProfile, JevRoutingProfile>(rawData, 'JevRoutingProfile', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<JevRoutingProfile>(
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

  /// Update a Team-specific JEV routing profile
  /// Updates a custom JEV routing profile belonging to the caller&#39;s Organization. Cross-tenant profile IDs return &#x60;404 Not Found&#x60;.  - Enforced by Casbin (&#x60;x-authz: {obj: team_jev, act: admin}&#x60;). 
  ///
  /// Parameters:
  /// * [profileId] - ULID of the Team JEV routing profile.
  /// * [updateJevRoutingProfileRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [JevRoutingProfile] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<JevRoutingProfile>> updateTeamJevProfile({ 
    required String profileId,
    required UpdateJevRoutingProfileRequest updateJevRoutingProfileRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/team/jev/profiles/{profileId}'.replaceAll('{' r'profileId' '}', Uri.encodeComponent(profileId.toString()),);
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
      _bodyData = jsonEncode(updateJevRoutingProfileRequest);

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

    JevRoutingProfile? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<JevRoutingProfile, JevRoutingProfile>(rawData, 'JevRoutingProfile', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<JevRoutingProfile>(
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

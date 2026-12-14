//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/account_model_policy.dart';
import 'package:hugo_api/src/model/account_model_policy_bundle.dart';
import 'package:hugo_api/src/model/available_models_response.dart';
import 'package:hugo_api/src/model/create_byok_key_request.dart';
import 'package:hugo_api/src/model/create_conversation_run_request.dart';
import 'package:hugo_api/src/model/create_model_profile_request.dart';
import 'package:hugo_api/src/model/create_user_byok_model_request.dart';
import 'package:hugo_api/src/model/effective_model_policy.dart';
import 'package:hugo_api/src/model/model_profile.dart';
import 'package:hugo_api/src/model/model_profile_list.dart';
import 'package:hugo_api/src/model/model_profile_scope.dart';
import 'package:hugo_api/src/model/model_provider_scope.dart';
import 'package:hugo_api/src/model/problem.dart';
import 'package:hugo_api/src/model/put_account_model_policy_request.dart';
import 'package:hugo_api/src/model/rotate_byok_key_request.dart';
import 'package:hugo_api/src/model/run.dart';
import 'package:hugo_api/src/model/select_decision.dart';
import 'package:hugo_api/src/model/select_run_model_request.dart';
import 'package:hugo_api/src/model/selectable_model_catalog.dart';
import 'package:hugo_api/src/model/test_model_profile_request.dart';
import 'package:hugo_api/src/model/update_model_profile_request.dart';
import 'package:hugo_api/src/model/update_user_byok_model_request.dart';
import 'package:hugo_api/src/model/user_byok_key.dart';
import 'package:hugo_api/src/model/user_byok_key_list.dart';
import 'package:hugo_api/src/model/user_byok_model.dart';
import 'package:hugo_api/src/model/user_byok_model_list.dart';

class ModelsApi {

  final Dio _dio;

  const ModelsApi(this._dio);

  /// Create a conversation run from a staged selection or inline prompt (F22 Step 2A)
  /// Implements F22 Step 2A (&#x60;POST /api/v1/bots/{botId}/conversations/{conversationId}/runs&#x60;). Accepts &#x60;{selection_id}&#x60; alone (atomically consuming the encrypted staged prompt via Redis &#x60;GETDEL&#x60;, zero prompt re-upload; returns &#x60;410 stage_expired&#x60; or &#x60;410 stage_already_consumed&#x60; on expiry/replay) or an inline &#x60;prompt_payload&#x60; / &#x60;blocks&#x60; / &#x60;text&#x60; with optional &#x60;selection&#x60; for 1-RTT execution. Persists the user message and run with pinned CR-010 selection metadata (&#x60;selection_id&#x60;, &#x60;selection_mode&#x60;, &#x60;profile_id&#x60;, &#x60;resolved_model&#x60;, &#x60;reasoning_effort&#x60;), forwards to an online bot (&#x60;200 OK&#x60;) or enqueues a durable offline command (&#x60;202 Accepted&#x60; with &#x60;X-Hugo-Command-Id&#x60;). Cross-tenant &#x60;botId&#x60; or &#x60;conversationId&#x60; returns &#x60;404 not_found&#x60;. 
  ///
  /// Parameters:
  /// * [botId] - Bot ULID.
  /// * [conversationId] - Conversation ULID belonging to `botId`.
  /// * [createConversationRunRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Run] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Run>> createConversationRun({ 
    required String botId,
    required String conversationId,
    required CreateConversationRunRequest createConversationRunRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/bots/{botId}/conversations/{conversationId}/runs'.replaceAll('{' r'botId' '}', Uri.encodeComponent(botId.toString()),).replaceAll('{' r'conversationId' '}', Uri.encodeComponent(conversationId.toString()),);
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
      _bodyData = jsonEncode(createConversationRunRequest);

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

    Run? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Run, Run>(rawData, 'Run', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Run>(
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

  /// Create a model profile
  /// Creates a natural-language &#x60;model_profiles&#x60; record (&#x60;scope&#x60;: &#x60;user&#x60;, &#x60;bot&#x60;, or &#x60;account&#x60;). Creating an &#x60;account&#x60;-scoped profile or setting &#x60;locked_by_org: true&#x60; requires &#x60;model_profile:admin&#x60; in addition to &#x60;model_profile:write&#x60;. Blocked unconditionally when the calling run is tainted (&#x60;403 taint_hard_block&#x60;, &#x60;POL-TAINT&#x60;). Emits &#x60;model.profile.changed&#x60;. 
  ///
  /// Parameters:
  /// * [createModelProfileRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [ModelProfile] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ModelProfile>> createModelProfile({ 
    required CreateModelProfileRequest createModelProfileRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/model-profiles';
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
      _bodyData = jsonEncode(createModelProfileRequest);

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

    ModelProfile? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ModelProfile, ModelProfile>(rawData, 'ModelProfile', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ModelProfile>(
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

  /// Add a Personal BYOK provider key
  /// Seals a write-only Personal BYOK provider key owned by the authenticated caller for their personal bots. Direct-to-provider only (bypasses Cloud Bifrost).  - Enforced by Casbin (&#x60;x-authz: {obj: user_byok, act: write}&#x60;). 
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
  /// Returns a [Future] containing a [Response] with a [UserByokKey] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<UserByokKey>> createMyByokKey({ 
    required CreateByokKeyRequest createByokKeyRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/me/byok/keys';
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

    UserByokKey? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<UserByokKey, UserByokKey>(rawData, 'UserByokKey', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<UserByokKey>(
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

  /// Define a Personal BYOK model for the caller&#39;s bots
  /// Registers a personal model entry bound to one of the caller&#39;s active Personal BYOK keys (&#x60;personal_byok:&lt;provider&gt;/&lt;model_id&gt;&#x60;). Executed directly from the bot runtime to the upstream provider without Cloud Bifrost.  - Enforced by Casbin (&#x60;x-authz: {obj: user_byok, act: write}&#x60;). 
  ///
  /// Parameters:
  /// * [createUserByokModelRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [UserByokModel] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<UserByokModel>> createMyByokModel({ 
    required CreateUserByokModelRequest createUserByokModelRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/me/byok/models';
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
      _bodyData = jsonEncode(createUserByokModelRequest);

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

    UserByokModel? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<UserByokModel, UserByokModel>(rawData, 'UserByokModel', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<UserByokModel>(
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

  /// Delete a scoped model policy override
  /// Deletes a non-default per-bot or per-role &#x60;account_model_policies&#x60; override by ULID. Refuses deletion of the account default policy with &#x60;422 validation_failed&#x60;. Cross-tenant overrides return &#x60;404 not_found&#x60;. Blocked when tainted (&#x60;403 taint_hard_block&#x60;). Emits &#x60;model.policy.changed&#x60;. Enforced by Casbin (&#x60;x-authz: {obj: model_policy, act: admin}&#x60;). 
  ///
  /// Parameters:
  /// * [overrideId] - Account model policy override ULID.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future]
  /// Throws [DioException] if API call or serialization fails
  Future<Response<void>> deleteAccountModelPolicyOverride({ 
    required String overrideId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/model-policy/overrides/{overrideId}'.replaceAll('{' r'overrideId' '}', Uri.encodeComponent(overrideId.toString()),);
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

  /// Delete a model profile
  /// Soft-deletes a &#x60;model_profiles&#x60; record. Deleting an &#x60;account&#x60;-scoped or &#x60;locked_by_org&#x60; profile (or another user&#39;s &#x60;user&#x60;-scoped profile) requires &#x60;model_profile:admin&#x60;. Returns &#x60;409 profile_in_use&#x60; when referenced by an active &#x60;account_model_policies.locked_profile_id&#x60;. Blocked when tainted (&#x60;403 taint_hard_block&#x60;). Emits &#x60;model.profile.changed&#x60;. 
  ///
  /// Parameters:
  /// * [profileId] - Model profile ULID.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future]
  /// Throws [DioException] if API call or serialization fails
  Future<Response<void>> deleteModelProfile({ 
    required String profileId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/model-profiles/{profileId}'.replaceAll('{' r'profileId' '}', Uri.encodeComponent(profileId.toString()),);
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

  /// Delete a Personal BYOK model
  /// Deletes a caller-owned Personal BYOK model entry. Returns &#x60;404&#x60; for models owned by another user or account.  - Enforced by Casbin (&#x60;x-authz: {obj: user_byok, act: write}&#x60;). 
  ///
  /// Parameters:
  /// * [modelId] - ULID of the Personal BYOK model.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future]
  /// Throws [DioException] if API call or serialization fails
  Future<Response<void>> deleteMyByokModel({ 
    required String modelId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/me/byok/models/{modelId}'.replaceAll('{' r'modelId' '}', Uri.encodeComponent(modelId.toString()),);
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

  /// Get account model governance policy and overrides
  /// Returns the active account&#39;s default &#x60;account_model_policies&#x60; row (if configured) and all per-bot / per-role governance overrides within the caller&#39;s tenant. Enforced by Casbin (&#x60;x-authz: {obj: model_policy, act: read}&#x60;). 
  ///
  /// Parameters:
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [AccountModelPolicyBundle] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<AccountModelPolicyBundle>> getAccountModelPolicy({ 
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/model-policy';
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

    AccountModelPolicyBundle? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<AccountModelPolicyBundle, AccountModelPolicyBundle>(rawData, 'AccountModelPolicyBundle', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<AccountModelPolicyBundle>(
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

  /// Resolve effective model governance policy
  /// Computes the strictest-wins &#x60;EffectiveModelPolicy&#x60; intersection across the account default policy, optional &#x60;bot_id&#x60; override, and the caller&#39;s assigned Casbin domain roles (or an explicit &#x60;role_name&#x60; query parameter when the caller holds &#x60;model_policy:admin&#x60;). Cross-tenant &#x60;bot_id&#x60; returns &#x60;404 not_found&#x60;. 
  ///
  /// Parameters:
  /// * [botId] - Optional bot ULID to include bot-scoped overrides.
  /// * [roleName] - Optional role name preview (requires `model_policy:admin` when inspecting a role other than the caller's own).
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [EffectiveModelPolicy] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<EffectiveModelPolicy>> getEffectiveModelPolicy({ 
    String? botId,
    String? roleName,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/model-policy/effective';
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
      if (botId != null) r'bot_id': botId,
      if (roleName != null) r'role_name': roleName,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    EffectiveModelPolicy? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<EffectiveModelPolicy, EffectiveModelPolicy>(rawData, 'EffectiveModelPolicy', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<EffectiveModelPolicy>(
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

  /// Get a model profile
  /// Returns a single &#x60;model_profiles&#x60; record by ULID within the caller&#39;s tenant. Cross-tenant or invisible user-scoped profiles return &#x60;404 not_found&#x60; with an email-free refusal audit row. 
  ///
  /// Parameters:
  /// * [profileId] - Model profile ULID.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [ModelProfile] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ModelProfile>> getModelProfile({ 
    required String profileId,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/model-profiles/{profileId}'.replaceAll('{' r'profileId' '}', Uri.encodeComponent(profileId.toString()),);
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

    ModelProfile? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ModelProfile, ModelProfile>(rawData, 'ModelProfile', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ModelProfile>(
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

  /// List visible model profiles
  /// Returns natural-language &#x60;model_profiles&#x60; visible to the signed-in caller within the active tenant account (account-scoped, bot-scoped, and the caller&#39;s own user-scoped profiles; admins holding &#x60;model_profile:admin&#x60; may inspect all user-scoped profiles in the tenant). Supports optional filtering by &#x60;scope&#x60; and &#x60;bot_id&#x60;, plus opaque cursor pagination. Enforced by Casbin (&#x60;x-authz: {obj: model_profile, act: read}&#x60;). 
  ///
  /// Parameters:
  /// * [scope] - Optional scope filter (`user`, `bot`, or `account`).
  /// * [botId] - Optional bot ULID filter (cross-tenant bot returns 404).
  /// * [cursor] 
  /// * [limit] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [ModelProfileList] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ModelProfileList>> listModelProfiles({ 
    ModelProfileScope? scope,
    String? botId,
    String? cursor,
    int? limit = 50,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/model-profiles';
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
      if (scope != null) r'scope': scope,
      if (botId != null) r'bot_id': botId,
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

    ModelProfileList? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ModelProfileList, ModelProfileList>(rawData, 'ModelProfileList', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ModelProfileList>(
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

  /// List caller&#39;s bot-selectable models grouped by inference tier
  /// Returns all bot-selectable models available to the authenticated caller, grouped cleanly into: 1. **HuGo Inference** (&#x60;routing_plane: \&quot;cloud_bifrost\&quot;&#x60; — Cloud Bifrost Router) 2. **Team / Org Models** (populated only when caller belongs to an &#x60;org&#x60;    account with active Team/Org Token or Team BYOK, strictly filtered to    models ENABLED by the Team/Org Admin; empty for standalone &#x60;personal&#x60; accounts) 3. **Personal BYOK Models** (&#x60;routing_plane: \&quot;direct_provider\&quot;&#x60; — user&#39;s own    enabled personal BYOK models bypassing Cloud Bifrost)  - Enforced by Casbin (&#x60;x-authz: {obj: user_byok, act: read}&#x60;). 
  ///
  /// Parameters:
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [AvailableModelsResponse] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<AvailableModelsResponse>> listMyAvailableModels({ 
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/me/available-models';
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

    AvailableModelsResponse? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<AvailableModelsResponse, AvailableModelsResponse>(rawData, 'AvailableModelsResponse', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<AvailableModelsResponse>(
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

  /// List caller&#39;s Personal BYOK provider keys (metadata only)
  /// Lists write-only Personal BYOK provider keys owned by the authenticated caller in the active account. Personal BYOK keys route directly from the bot runtime to the upstream provider and never traverse the Cloud Bifrost Router.  - Enforced by Casbin (&#x60;x-authz: {obj: user_byok, act: read}&#x60;). 
  ///
  /// Parameters:
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [UserByokKeyList] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<UserByokKeyList>> listMyByokKeys({ 
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/me/byok/keys';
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

    UserByokKeyList? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<UserByokKeyList, UserByokKeyList>(rawData, 'UserByokKeyList', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<UserByokKeyList>(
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

  /// List caller&#39;s Personal BYOK models
  /// Lists personal models configured by the authenticated caller against their Personal BYOK keys for use on their bots.  - Enforced by Casbin (&#x60;x-authz: {obj: user_byok, act: read}&#x60;). 
  ///
  /// Parameters:
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [UserByokModelList] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<UserByokModelList>> listMyByokModels({ 
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/me/byok/models';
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

    UserByokModelList? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<UserByokModelList, UserByokModelList>(rawData, 'UserByokModelList', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<UserByokModelList>(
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

  /// List permitted cloud and local selectable models
  /// Returns the unified selectable model catalog (&#x60;cloud:&lt;provider&gt;/&lt;model&gt;&#x60; plus any eligible &#x60;local:&#x60; candidates) filtered by the caller&#39;s resolved &#x60;EffectiveModelPolicy&#x60;, alongside that &#x60;effective_policy&#x60; object so Web, Mobile, Desktop, and CLI pickers render the active governance banner and permitted models in one request. Under &#x60;cloud_auto_only&#x60;, returns the managed policy banner and managed auto targets without exposing disallowed manual picks. 
  ///
  /// Parameters:
  /// * [botId] - Optional bot ULID used to resolve bot-scoped model policy overrides.
  /// * [scope] - Optional provider scope filter (`cloud` or `local`).
  /// * [requiresTools] - When true, return only models supporting tool calling.
  /// * [requiresVision] - When true, return only models supporting vision inputs.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [SelectableModelCatalog] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<SelectableModelCatalog>> listSelectableModels({ 
    String? botId,
    ModelProviderScope? scope,
    bool? requiresTools,
    bool? requiresVision,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/models/catalog';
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
      if (botId != null) r'bot_id': botId,
      if (scope != null) r'scope': scope,
      if (requiresTools != null) r'requires_tools': requiresTools,
      if (requiresVision != null) r'requires_vision': requiresVision,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    SelectableModelCatalog? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<SelectableModelCatalog, SelectableModelCatalog>(rawData, 'SelectableModelCatalog', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<SelectableModelCatalog>(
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

  /// Upsert account model governance policy or override
  /// Creates or updates the account-default &#x60;account_model_policies&#x60; row (&#x60;bot_id&#x60; and &#x60;role_name&#x60; omitted) or a scoped per-bot / per-role override. Enforces optimistic concurrency (&#x60;version&#x60; mismatch returns &#x60;409 conflict&#x60;), validates tenant ownership of &#x60;bot_id&#x60; and &#x60;locked_profile_id&#x60; (&#x60;404 not_found&#x60; cross-tenant), blocks tainted runs unconditionally (&#x60;403 taint_hard_block&#x60;), and emits &#x60;model.policy.changed&#x60;. Enforced by Casbin (&#x60;x-authz: {obj: model_policy, act: admin}&#x60;). 
  ///
  /// Parameters:
  /// * [putAccountModelPolicyRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [AccountModelPolicy] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<AccountModelPolicy>> putAccountModelPolicy({ 
    required PutAccountModelPolicyRequest putAccountModelPolicyRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/model-policy';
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
      _bodyData = jsonEncode(putAccountModelPolicyRequest);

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

    AccountModelPolicy? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<AccountModelPolicy, AccountModelPolicy>(rawData, 'AccountModelPolicy', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<AccountModelPolicy>(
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

  /// Revoke a Personal BYOK provider key
  /// Revokes a Personal BYOK provider key owned by the caller and scrubs its sealed ciphertext.  - Enforced by Casbin (&#x60;x-authz: {obj: user_byok, act: write}&#x60;). 
  ///
  /// Parameters:
  /// * [keyId] - ULID of the Personal BYOK key.
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [UserByokKey] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<UserByokKey>> revokeMyByokKey({ 
    required String keyId,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/me/byok/keys/{keyId}'.replaceAll('{' r'keyId' '}', Uri.encodeComponent(keyId.toString()),);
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

    UserByokKey? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<UserByokKey, UserByokKey>(rawData, 'UserByokKey', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<UserByokKey>(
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

  /// Rotate a Personal BYOK provider key
  /// Re-seals an active Personal BYOK provider key owned by the authenticated caller. Returns &#x60;404&#x60; for keys owned by another user or account.  - Enforced by Casbin (&#x60;x-authz: {obj: user_byok, act: write}&#x60;). 
  ///
  /// Parameters:
  /// * [keyId] - ULID of the Personal BYOK key.
  /// * [rotateByokKeyRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [UserByokKey] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<UserByokKey>> rotateMyByokKey({ 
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
    final _path = r'/api/v1/me/byok/keys/{keyId}/rotate'.replaceAll('{' r'keyId' '}', Uri.encodeComponent(keyId.toString()),);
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

    UserByokKey? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<UserByokKey, UserByokKey>(rawData, 'UserByokKey', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<UserByokKey>(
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

  /// Pre-flight model selection and prompt staging for a bot run (F22 Step 1)
  /// Implements F22 Step 1 (&#x60;POST /api/v1/bots/{botId}/runs/select&#x60;). Evaluates the requested &#x60;ModelSelection&#x60; (&#x60;cloud&#x60;, &#x60;profile&#x60;, or &#x60;manual&#x60;) against the caller&#39;s &#x60;EffectiveModelPolicy&#x60;, optionally mints a new persisted &#x60;conversation_id&#x60; when omitted, stages the encrypted &#x60;prompt_payload&#x60; into the tenant-isolated short-lived Redis store (&#x60;60s&#x60; default TTL) so Step 2 avoids prompt re-upload, writes a &#x60;model_selection_receipts&#x60; row, and emits &#x60;model.selection.resolved&#x60; (never carrying prompt content). Rejects disallowed modes/models (including &#x60;cloud_auto_only&#x60; Auto Lockdown) with &#x60;403 model_policy_violation&#x60; and an &#x60;audit_events&#x60; row. Rejects payloads exceeding the staging byte cap with &#x60;413 stage_payload_too_large&#x60;. 
  ///
  /// Parameters:
  /// * [botId] - Bot ULID.
  /// * [selectRunModelRequest] 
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
  Future<Response<SelectDecision>> selectRunModel({ 
    required String botId,
    required SelectRunModelRequest selectRunModelRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/bots/{botId}/runs/select'.replaceAll('{' r'botId' '}', Uri.encodeComponent(botId.toString()),);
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
      _bodyData = jsonEncode(selectRunModelRequest);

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

  /// Dry-run a model profile against a sample prompt
  /// Evaluates a stored (&#x60;profile_id&#x60;) or inline (&#x60;profile_text&#x60;) natural-language model profile against a sample prompt using &#x60;ModelSelector.TestProfile&#x60;. Does not stage the prompt or persist a selection receipt. Cross-tenant &#x60;profile_id&#x60; or &#x60;bot_id&#x60; returns &#x60;404 not_found&#x60;. 
  ///
  /// Parameters:
  /// * [testModelProfileRequest] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [SelectDecision] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<SelectDecision>> testModelProfile({ 
    required TestModelProfileRequest testModelProfileRequest,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/model-profiles:test';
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
      _bodyData = jsonEncode(testModelProfileRequest);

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

  /// Update a model profile
  /// Applies an optimistic-concurrency update (&#x60;version&#x60; must match the stored row or &#x60;409 conflict&#x60; is returned). Modifying an &#x60;account&#x60;-scoped profile, a &#x60;locked_by_org&#x60; profile, toggling &#x60;locked_by_org&#x60;, or modifying another user&#39;s &#x60;user&#x60;-scoped profile requires &#x60;model_profile:admin&#x60;. Blocked when the calling run is tainted (&#x60;403 taint_hard_block&#x60;). Emits &#x60;model.profile.changed&#x60;. 
  ///
  /// Parameters:
  /// * [profileId] - Model profile ULID.
  /// * [updateModelProfileRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [ModelProfile] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ModelProfile>> updateModelProfile({ 
    required String profileId,
    required UpdateModelProfileRequest updateModelProfileRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/model-profiles/{profileId}'.replaceAll('{' r'profileId' '}', Uri.encodeComponent(profileId.toString()),);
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
      _bodyData = jsonEncode(updateModelProfileRequest);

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

    ModelProfile? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ModelProfile, ModelProfile>(rawData, 'ModelProfile', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ModelProfile>(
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

  /// Update or toggle a Personal BYOK model
  /// Updates display metadata, capability flags, or enabled state of a caller&#39;s Personal BYOK model. Returns &#x60;404&#x60; for models owned by another user or account.  - Enforced by Casbin (&#x60;x-authz: {obj: user_byok, act: write}&#x60;). 
  ///
  /// Parameters:
  /// * [modelId] - ULID of the Personal BYOK model.
  /// * [updateUserByokModelRequest] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [UserByokModel] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<UserByokModel>> updateMyByokModel({ 
    required String modelId,
    required UpdateUserByokModelRequest updateUserByokModelRequest,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/me/byok/models/{modelId}'.replaceAll('{' r'modelId' '}', Uri.encodeComponent(modelId.toString()),);
    final _options = Options(
      method: r'PATCH',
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
      _bodyData = jsonEncode(updateUserByokModelRequest);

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

    UserByokModel? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<UserByokModel, UserByokModel>(rawData, 'UserByokModel', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<UserByokModel>(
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

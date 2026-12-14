//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/app_auth_handoff_complete_request.dart';
import 'package:hugo_api/src/model/app_auth_handoff_complete_response.dart';
import 'package:hugo_api/src/model/app_auth_handoff_exchange_request.dart';
import 'package:hugo_api/src/model/app_auth_handoff_start_request.dart';
import 'package:hugo_api/src/model/app_auth_handoff_start_response.dart';
import 'package:hugo_api/src/model/choose_account_request.dart';
import 'package:hugo_api/src/model/chooser_challenge.dart';
import 'package:hugo_api/src/model/login_request.dart';
import 'package:hugo_api/src/model/logout_request.dart';
import 'package:hugo_api/src/model/password_login_request.dart';
import 'package:hugo_api/src/model/problem.dart';
import 'package:hugo_api/src/model/public_auth_provider_list.dart';
import 'package:hugo_api/src/model/reauth_request_approve_request.dart';
import 'package:hugo_api/src/model/reauth_request_approve_response.dart';
import 'package:hugo_api/src/model/reauth_request_create_request.dart';
import 'package:hugo_api/src/model/reauth_request_create_response.dart';
import 'package:hugo_api/src/model/reauth_request_list.dart';
import 'package:hugo_api/src/model/reauth_request_poll_request.dart';
import 'package:hugo_api/src/model/reauth_request_poll_response.dart';
import 'package:hugo_api/src/model/refresh_session_request.dart';
import 'package:hugo_api/src/model/session.dart';
import 'package:hugo_api/src/model/signup_request.dart';

class AuthApi {

  final Dio _dio;

  const AuthApi(this._dio);

  /// Approve or deny companion/subagent re-auth request
  /// Approves or denies a pending companion or subagent re-auth request from a signed-in human endpoint (&#x60;ios&#x60;, &#x60;macos&#x60;, &#x60;windows&#x60;, &#x60;android&#x60;, &#x60;web&#x60;). Approval binds a fresh class-scoped credential respecting &#x60;TokenPolicy&#x60; for single-use retrieval by the parked companion or subagent. 
  ///
  /// Parameters:
  /// * [requestId] - Re-auth request ULID.
  /// * [reauthRequestApproveRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [ReauthRequestApproveResponse] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ReauthRequestApproveResponse>> approveReauthRequest({ 
    required String requestId,
    required ReauthRequestApproveRequest reauthRequestApproveRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/auth/reauth/requests/{requestId}/approve'.replaceAll('{' r'requestId' '}', Uri.encodeComponent(requestId.toString()),);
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
      _bodyData = jsonEncode(reauthRequestApproveRequest);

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

    ReauthRequestApproveResponse? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ReauthRequestApproveResponse, ReauthRequestApproveResponse>(rawData, 'ReauthRequestApproveResponse', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ReauthRequestApproveResponse>(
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

  /// Choose account
  /// Consumes a signed 5-minute EdDSA chooser ticket (from &#x60;chooser_ticket&#x60; in the JSON body or the fallback &#x60;hugo_chooser&#x60; HttpOnly cookie), verifies the signature, expiry, single-use consumption, and membership in the requested &#x60;account_id&#x60;, and issues a 15-minute EdDSA access JWT and rotating SHA-256-hashed refresh token for that account. 
  ///
  /// Parameters:
  /// * [chooseAccountRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Session] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Session>> chooseAccount({ 
    required ChooseAccountRequest chooseAccountRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/auth/choose-account';
    final _options = Options(
      method: r'POST',
      headers: <String, dynamic>{
        if (idempotencyKey != null) r'Idempotency-Key': idempotencyKey,
        ...?headers,
      },
      extra: <String, dynamic>{
        'secure': <Map<String, String>>[],
        ...?extra,
      },
      contentType: 'application/json',
      validateStatus: validateStatus,
    );

    dynamic _bodyData;

    try {
      _bodyData = jsonEncode(chooseAccountRequest);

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

    Session? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Session, Session>(rawData, 'Session', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Session>(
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

  /// Complete web-login app auth handoff
  /// Called by the signed-in browser completion page (&#x60;/auth/app-complete&#x60;) to bind a pending app handoff to the caller&#39;s active account and mint a single-use, 120-second &#x60;exchange_code&#x60; and &#x60;manual_code&#x60; (stored strictly as SHA-256 digests). Echoes the non-secret correlation &#x60;state&#x60; stored on &#x60;auth_handoffs&#x60;; the browser page pairs it with its client-side &#x60;handoff_key&#x60; from &#x60;sessionStorage&#x60; to post &#x60;{handoff_id, exchange_code, state}&#x60; with header &#x60;X-Hugo-Handoff-Key&#x60; to &#x60;callback_url&#x60; (&#x60;http://127.0.0.1:&lt;port&gt;/auth/callback&#x60;), or displays the manual fallback code. 
  ///
  /// Parameters:
  /// * [handoffId] - Pending app auth handoff ULID.
  /// * [idempotencyKey] 
  /// * [appAuthHandoffCompleteRequest] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [AppAuthHandoffCompleteResponse] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<AppAuthHandoffCompleteResponse>> completeAppAuthHandoff({ 
    required String handoffId,
    String? idempotencyKey,
    AppAuthHandoffCompleteRequest? appAuthHandoffCompleteRequest,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/auth/app/handoffs/{handoffId}/complete'.replaceAll('{' r'handoffId' '}', Uri.encodeComponent(handoffId.toString()),);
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
      _bodyData = jsonEncode(appAuthHandoffCompleteRequest);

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

    AppAuthHandoffCompleteResponse? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<AppAuthHandoffCompleteResponse, AppAuthHandoffCompleteResponse>(rawData, 'AppAuthHandoffCompleteResponse', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<AppAuthHandoffCompleteResponse>(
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

  /// Request companion or subagent re-authorization
  /// Initiates a deterministic re-auth handoff (&#x60;F31&#x60;) for a headless &#x60;companion_daemon&#x60; or &#x60;subagent_worker&#x60; whose token expired or was revoked. Parks in-flight work (&#x60;parked_run_id&#x60;), persists a pending &#x60;reauth_requests&#x60; row, and dispatches an account-wide urgent notification via the universal notification service (&#x60;F33&#x60;) to the owner&#39;s human-attended endpoints (&#x60;ios&#x60;, &#x60;macos&#x60;, &#x60;windows&#x60;, &#x60;android&#x60;, &#x60;web&#x60;), never to companions. Replaying an &#x60;Idempotency-Key&#x60; with matching fields while pending rotates &#x60;poll_secret&#x60; in place without resending notifications (invalidating the prior secret); reusing the key with different fields returns &#x60;409&#x60; (&#x60;idempotency_key_reuse&#x60;). 
  ///
  /// Parameters:
  /// * [reauthRequestCreateRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [ReauthRequestCreateResponse] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ReauthRequestCreateResponse>> createReauthRequest({ 
    required ReauthRequestCreateRequest reauthRequestCreateRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/auth/reauth/requests';
    final _options = Options(
      method: r'POST',
      headers: <String, dynamic>{
        if (idempotencyKey != null) r'Idempotency-Key': idempotencyKey,
        ...?headers,
      },
      extra: <String, dynamic>{
        'secure': <Map<String, String>>[],
        ...?extra,
      },
      contentType: 'application/json',
      validateStatus: validateStatus,
    );

    dynamic _bodyData;

    try {
      _bodyData = jsonEncode(reauthRequestCreateRequest);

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

    ReauthRequestCreateResponse? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ReauthRequestCreateResponse, ReauthRequestCreateResponse>(rawData, 'ReauthRequestCreateResponse', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ReauthRequestCreateResponse>(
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

  /// Exchange app auth handoff code for session
  /// Atomically consumes a completed single-use &#x60;exchange_code&#x60; (or manual fallback code) after verifying the PKCE S256 &#x60;code_verifier&#x60;, &#x60;state&#x60;, and &#x60;sha256(handoff_key) &#x3D;&#x3D; handoff_key_hash&#x60; in constant time, issuing a class-scoped &#x60;Session&#x60; respecting the active tenant and platform &#x60;TokenPolicy&#x60;. Any refusal returns the single uniform &#x60;401 invalid_credentials&#x60; response. 
  ///
  /// Parameters:
  /// * [appAuthHandoffExchangeRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Session] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Session>> exchangeAppAuthHandoff({ 
    required AppAuthHandoffExchangeRequest appAuthHandoffExchangeRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/auth/app/handoffs/exchange';
    final _options = Options(
      method: r'POST',
      headers: <String, dynamic>{
        if (idempotencyKey != null) r'Idempotency-Key': idempotencyKey,
        ...?headers,
      },
      extra: <String, dynamic>{
        'secure': <Map<String, String>>[],
        ...?extra,
      },
      contentType: 'application/json',
      validateStatus: validateStatus,
    );

    dynamic _bodyData;

    try {
      _bodyData = jsonEncode(appAuthHandoffExchangeRequest);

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

    Session? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Session, Session>(rawData, 'Session', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Session>(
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

  /// List enabled public auth providers
  /// Returns the sanitized list of enabled OIDC sign-in providers (including configured Google / Gmail &#x60;ssokit&#x60; OIDC providers with &#x60;provider_preset: google&#x60;) so login screens render provider buttons before a session exists. Never returns client secrets, &#x60;secret_ref&#x60;, or tenant-private settings. 
  ///
  /// Parameters:
  /// * [accountSlug] - Optional tenant account slug to scope workspace-configured SSO providers.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [PublicAuthProviderList] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<PublicAuthProviderList>> listPublicAuthProviders({ 
    String? accountSlug,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/auth/providers';
    final _options = Options(
      method: r'GET',
      headers: <String, dynamic>{
        ...?headers,
      },
      extra: <String, dynamic>{
        'secure': <Map<String, String>>[],
        ...?extra,
      },
      validateStatus: validateStatus,
    );

    final _queryParameters = <String, dynamic>{
      if (accountSlug != null) r'account_slug': accountSlug,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    PublicAuthProviderList? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<PublicAuthProviderList, PublicAuthProviderList>(rawData, 'PublicAuthProviderList', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<PublicAuthProviderList>(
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

  /// List pending companion and subagent re-auth requests
  /// Returns cursor-paginated companion and subagent re-auth requests belonging to the authenticated caller in their active tenant account (&#x60;S44&#x60;). 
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
  /// Returns a [Future] containing a [Response] with a [ReauthRequestList] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ReauthRequestList>> listReauthRequests({ 
    String? cursor,
    int? limit = 50,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/auth/reauth/requests';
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

    ReauthRequestList? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ReauthRequestList, ReauthRequestList>(rawData, 'ReauthRequestList', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ReauthRequestList>(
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

  /// Login
  /// Exchanges an OIDC &#x60;id_token&#x60; (&#x60;{auth_type: \&quot;sso\&quot;, idp, id_token, nonce}&#x60;) through &#x60;ssokit&#x60; (&#x60;Validator.Validate&#x60; + &#x60;Linker.Link&#x60;), or — strictly in &#x60;local&#x60;, &#x60;ci&#x60;, and &#x60;dev&#x60; environments — a &#x60;hugo dev token&#x60; JWT (&#x60;{auth_type: \&quot;test\&quot;, token}&#x60;), for a HUGO session.  - Single active account returns &#x60;200 OK&#x60; with a 15-minute EdDSA access JWT   and rotating SHA-256-hashed refresh token (&#x60;Session&#x60;) plus an &#x60;HttpOnly&#x60;   &#x60;hugo_refresh&#x60; cookie. - Multiple active accounts return &#x60;202 Accepted&#x60; with a signed 5-minute   EdDSA chooser ticket (&#x60;ChooserChallenge&#x60;) to be consumed by   &#x60;POST /api/v1/auth/choose-account&#x60;. - Every token or link refusal returns the single uniform   &#x60;401 invalid_credentials&#x60; problem+json body without logging tokens,   secrets, or e-mail addresses. 
  ///
  /// Parameters:
  /// * [loginRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Session] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Session>> login({ 
    required LoginRequest loginRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/auth/login';
    final _options = Options(
      method: r'POST',
      headers: <String, dynamic>{
        if (idempotencyKey != null) r'Idempotency-Key': idempotencyKey,
        ...?headers,
      },
      extra: <String, dynamic>{
        'secure': <Map<String, String>>[],
        ...?extra,
      },
      contentType: 'application/json',
      validateStatus: validateStatus,
    );

    dynamic _bodyData;

    try {
      _bodyData = jsonEncode(loginRequest);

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

    Session? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Session, Session>(rawData, 'Session', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Session>(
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

  /// Logout
  /// Revokes the caller&#39;s session row in &#x60;sessions&#x60; (and optional refresh token or all sessions in the active account), clears the &#x60;hugo_refresh&#x60; HttpOnly cookie, and publishes a &#x60;session.revoked&#x60; event on &#x60;ports.Bus&#x60;. Subsequent refresh attempts with a revoked refresh token return &#x60;401 invalid_credentials&#x60;.  Authorized by Casbin (&#x60;self&#x60;, &#x60;write&#x60;). Addressing another tenant&#39;s account or session answers &#x60;404 not_found&#x60; and records a refusal row in &#x60;audit_events&#x60; without the target name. 
  ///
  /// Parameters:
  /// * [logoutRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Session] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Session>> logout({ 
    required LogoutRequest logoutRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/auth/logout';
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
      _bodyData = jsonEncode(logoutRequest);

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

    Session? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Session, Session>(rawData, 'Session', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Session>(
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

  /// Password login
  /// Authenticates an active user using a case-insensitive username or email identifier and password verified in constant time against an Argon2id credential stored in &#x60;user_password_credentials&#x60; (&#x60;CR-022&#x60;).  - Single active account returns &#x60;200 OK&#x60; with a 15-minute EdDSA access JWT   and rotating SHA-256-hashed refresh token (&#x60;Session&#x60;) plus an &#x60;HttpOnly&#x60;   &#x60;hugo_refresh&#x60; cookie (&#x60;Cache-Control: no-store&#x60;). - Multiple active accounts return &#x60;202 Accepted&#x60; with a signed 5-minute   EdDSA chooser ticket (&#x60;ChooserChallenge&#x60;) consumed by   &#x60;POST /api/v1/auth/choose-account&#x60;. - Every credential refusal (unknown identifier, missing credential, wrong   password, inactive user, or no active account) runs constant-time   Argon2id verification and returns the single uniform   &#x60;401 invalid_credentials&#x60; problem+json body logged at &#x60;INFO&#x60; without   recording identifiers, emails, usernames, or passwords. - Per-IP and per-identifier rate limiting returns &#x60;429 rate_limited&#x60;. 
  ///
  /// Parameters:
  /// * [passwordLoginRequest] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Session] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Session>> passwordLogin({ 
    required PasswordLoginRequest passwordLoginRequest,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/auth/password/login';
    final _options = Options(
      method: r'POST',
      headers: <String, dynamic>{
        ...?headers,
      },
      extra: <String, dynamic>{
        'secure': <Map<String, String>>[],
        ...?extra,
      },
      contentType: 'application/json',
      validateStatus: validateStatus,
    );

    dynamic _bodyData;

    try {
      _bodyData = jsonEncode(passwordLoginRequest);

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

    Session? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Session, Session>(rawData, 'Session', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Session>(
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

  /// Poll companion or subagent re-auth request
  /// Polled by the headless companion or subagent worker using its single-use &#x60;poll_secret&#x60;. Returns &#x60;status: pending&#x60; while awaiting owner action, or atomically consumes an &#x60;approved&#x60; request and returns the fresh &#x60;Session&#x60; so parked work resumes without data loss. Invalid secrets return uniform &#x60;401 invalid_credentials&#x60;. 
  ///
  /// Parameters:
  /// * [requestId] - Re-auth request ULID.
  /// * [reauthRequestPollRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [ReauthRequestPollResponse] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<ReauthRequestPollResponse>> pollReauthRequest({ 
    required String requestId,
    required ReauthRequestPollRequest reauthRequestPollRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/auth/reauth/requests/{requestId}/poll'.replaceAll('{' r'requestId' '}', Uri.encodeComponent(requestId.toString()),);
    final _options = Options(
      method: r'POST',
      headers: <String, dynamic>{
        if (idempotencyKey != null) r'Idempotency-Key': idempotencyKey,
        ...?headers,
      },
      extra: <String, dynamic>{
        'secure': <Map<String, String>>[],
        ...?extra,
      },
      contentType: 'application/json',
      validateStatus: validateStatus,
    );

    dynamic _bodyData;

    try {
      _bodyData = jsonEncode(reauthRequestPollRequest);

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

    ReauthRequestPollResponse? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<ReauthRequestPollResponse, ReauthRequestPollResponse>(rawData, 'ReauthRequestPollResponse', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<ReauthRequestPollResponse>(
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

  /// Refresh session
  /// Exchanges a valid rotating refresh token (from &#x60;requestBody.refresh_token&#x60; or fallback &#x60;hugo_refresh&#x60; HttpOnly cookie) for a fresh 15-minute EdDSA access JWT and a newly rotated refresh token.  - Refresh tokens are stored SHA-256 hashed in &#x60;sessions&#x60; and rotated   atomically on every use. - Replaying an already-rotated or revoked refresh token revokes the   user&#39;s active sessions in that account and returns &#x60;401 invalid_credentials&#x60;. 
  ///
  /// Parameters:
  /// * [refreshSessionRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Session] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Session>> refreshSession({ 
    required RefreshSessionRequest refreshSessionRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/auth/refresh';
    final _options = Options(
      method: r'POST',
      headers: <String, dynamic>{
        if (idempotencyKey != null) r'Idempotency-Key': idempotencyKey,
        ...?headers,
      },
      extra: <String, dynamic>{
        'secure': <Map<String, String>>[],
        ...?extra,
      },
      contentType: 'application/json',
      validateStatus: validateStatus,
    );

    dynamic _bodyData;

    try {
      _bodyData = jsonEncode(refreshSessionRequest);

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

    Session? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Session, Session>(rawData, 'Session', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Session>(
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

  /// Secret-gated account sign-up
  /// Registers a new first-party password-authenticated user and personal workspace (&#x60;CR-026&#x60;) when an active non-empty sign-up secret is configured in GCP Secret Manager (&#x60;hugo-signup-secret&#x60; / &#x60;HUGO_SIGNUP_SECRET&#x60;).  - **Fail-closed when unconfigured:** if no GCP Secret is set (missing   secret, zero enabled versions, or empty/whitespace-only value), every   request is rejected with &#x60;403 Forbidden&#x60; (&#x60;code: \&quot;signup_disabled\&quot;&#x60;). - **Constant-time verification:** compares &#x60;signupSecret&#x60; (or fallback   &#x60;X-Hugo-Signup-Secret&#x60; header) using &#x60;crypto/subtle.ConstantTimeCompare&#x60;   without ever logging secrets, passwords, usernames, or email addresses. - **Atomic provisioning:** hashes the password with Argon2id   (&#x60;m&#x3D;65536,t&#x3D;3,p&#x3D;4&#x60;), creates the &#x60;users&#x60;, personal &#x60;accounts&#x60;,   &#x60;memberships&#x60;, &#x60;grants&#x60; (&#x60;owner&#x60;, synced to Casbin),   &#x60;user_password_credentials&#x60;, and hash-chained &#x60;audit_events&#x60; rows in   one transaction, issues a 15-minute EdDSA access JWT + rotating   &#x60;HttpOnly&#x60; &#x60;hugo_refresh&#x60; cookie (&#x60;Cache-Control: no-store&#x60;), and   returns &#x60;201 Created&#x60;. 
  ///
  /// Parameters:
  /// * [signupRequest] 
  /// * [xHugoSignupSecret] - Optional fallback header carrying the sign-up secret when `signupSecret` is omitted from the JSON body.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Session] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Session>> signUp({ 
    required SignupRequest signupRequest,
    String? xHugoSignupSecret,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/auth/signup';
    final _options = Options(
      method: r'POST',
      headers: <String, dynamic>{
        if (xHugoSignupSecret != null) r'X-Hugo-Signup-Secret': xHugoSignupSecret,
        ...?headers,
      },
      extra: <String, dynamic>{
        'secure': <Map<String, String>>[],
        ...?extra,
      },
      contentType: 'application/json',
      validateStatus: validateStatus,
    );

    dynamic _bodyData;

    try {
      _bodyData = jsonEncode(signupRequest);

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

    Session? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Session, Session>(rawData, 'Session', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Session>(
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

  /// Sso callback
  /// Completes an OIDC browser sign-in flow through &#x60;ssokit&#x60; (&#x60;Browser.Complete&#x60;, &#x60;Validator.Validate&#x60;, and &#x60;Linker.Link&#x60;).  - Consumes single-use state atomically; missing, expired, or reused state   returns &#x60;401 invalid_state&#x60;. - Every link refusal (&#x60;unknown_user&#x60;, &#x60;no_active_account&#x60;, &#x60;bind_race&#x60;,   &#x60;invalid_token&#x60;) answers with the same &#x60;401 invalid_credentials&#x60; body   and never logs tokens or e-mail addresses. - Matching a single active account issues a 15-minute EdDSA access JWT and   rotating SHA-256-hashed refresh token (&#x60;200&#x60; JSON or &#x60;302&#x60; redirect to   the validated &#x60;return_to&#x60; URL with an &#x60;HttpOnly&#x60; refresh cookie). - Matching multiple active accounts returns &#x60;202&#x60; with a signed 5-minute   chooser ticket (&#x60;ChooserChallenge&#x60;). 
  ///
  /// Parameters:
  /// * [code] - OAuth 2.0 authorization code issued by the identity provider.
  /// * [state] - Single-use opaque state token issued by `ssoStart`.
  /// * [error] - Optional OAuth 2.0 error code returned by the identity provider.
  /// * [errorDescription] - Optional OAuth 2.0 error description returned by the identity provider.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Session] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Session>> ssoCallback({ 
    String? code,
    String? state,
    String? error,
    String? errorDescription,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/auth/sso/callback';
    final _options = Options(
      method: r'GET',
      headers: <String, dynamic>{
        ...?headers,
      },
      extra: <String, dynamic>{
        'secure': <Map<String, String>>[],
        ...?extra,
      },
      validateStatus: validateStatus,
    );

    final _queryParameters = <String, dynamic>{
      if (code != null) r'code': code,
      if (state != null) r'state': state,
      if (error != null) r'error': error,
      if (errorDescription != null) r'error_description': errorDescription,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    Session? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Session, Session>(rawData, 'Session', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Session>(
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

  /// Sso start
  /// Starts an OIDC browser sign-in flow through &#x60;ssokit&#x60; (&#x60;Browser.Start&#x60;), validating &#x60;return_to&#x60; strictly against the configured provider&#39;s &#x60;redirect_uris&#x60; allowlist, persisting single-use PKCE/nonce/state in &#x60;sso_states&#x60;, and responding with &#x60;302 Found&#x60; to the identity provider&#39;s authorization endpoint.  - &#x60;return_to&#x60; values not present on the provider allowlist return   &#x60;422 validation_failed&#x60; with &#x60;pointer: \&quot;/return_to\&quot;&#x60;. - Unknown or disabled providers, or discovery failures, return   &#x60;503 upstream_unavailable&#x60;. 
  ///
  /// Parameters:
  /// * [idp] - Configured OIDC identity provider slug (e.g. `fake`, `okta`, `entra`).
  /// * [returnTo] - Allowlisted redirect URI or post-login URL registered in the provider's `redirect_uris`.
  /// * [loginHint] - Optional OIDC `login_hint` (such as user e-mail) forwarded to the IdP authorization endpoint.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [Session] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<Session>> ssoStart({ 
    String? idp,
    String? returnTo,
    String? loginHint,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/auth/sso/start';
    final _options = Options(
      method: r'GET',
      headers: <String, dynamic>{
        ...?headers,
      },
      extra: <String, dynamic>{
        'secure': <Map<String, String>>[],
        ...?extra,
      },
      validateStatus: validateStatus,
    );

    final _queryParameters = <String, dynamic>{
      if (idp != null) r'idp': idp,
      if (returnTo != null) r'return_to': returnTo,
      if (loginHint != null) r'login_hint': loginHint,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    Session? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<Session, Session>(rawData, 'Session', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<Session>(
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

  /// Start web-login app auth handoff
  /// Initiates a web-login-first PKCE S256 authentication handoff (&#x60;F30&#x60;) for a desktop, CLI, mobile, or browser extension client. The client generates &#x60;(code_verifier, code_challenge)&#x60;, a non-secret correlation &#x60;state&#x60;, and a 256-bit secret &#x60;handoff_key&#x60;, transmitting only &#x60;sha256(handoff_key)&#x60; as &#x60;handoff_key_hash&#x60;. Returns an &#x60;authorize_url&#x60; to open in the system browser (with &#x60;#handoff_key&#x3D;&lt;handoff_key&gt;&#x60; appended strictly as a client-side URL fragment never sent to the server); upon completion, the web landing page delivers a single-use &#x60;exchange_code&#x60; and &#x60;state&#x60; via &#x60;POST http://127.0.0.1:&lt;port&gt;/auth/callback&#x60; with &#x60;X-Hugo-Handoff-Key&#x60; (or mobile deep link / manual one-time code fallback). Raw tokens never appear in URLs or browser history. 
  ///
  /// Parameters:
  /// * [appAuthHandoffStartRequest] 
  /// * [idempotencyKey] 
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future] containing a [Response] with a [AppAuthHandoffStartResponse] as data
  /// Throws [DioException] if API call or serialization fails
  Future<Response<AppAuthHandoffStartResponse>> startAppAuthHandoff({ 
    required AppAuthHandoffStartRequest appAuthHandoffStartRequest,
    String? idempotencyKey,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/auth/app/handoffs';
    final _options = Options(
      method: r'POST',
      headers: <String, dynamic>{
        if (idempotencyKey != null) r'Idempotency-Key': idempotencyKey,
        ...?headers,
      },
      extra: <String, dynamic>{
        'secure': <Map<String, String>>[],
        ...?extra,
      },
      contentType: 'application/json',
      validateStatus: validateStatus,
    );

    dynamic _bodyData;

    try {
      _bodyData = jsonEncode(appAuthHandoffStartRequest);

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

    AppAuthHandoffStartResponse? _responseData;

    try {
final rawData = _response.data;
_responseData = rawData == null ? null : deserialize<AppAuthHandoffStartResponse, AppAuthHandoffStartResponse>(rawData, 'AppAuthHandoffStartResponse', growable: true);

    } catch (error, stackTrace) {
      throw DioException(
        requestOptions: _response.requestOptions,
        response: _response,
        type: DioExceptionType.unknown,
        error: error,
        stackTrace: stackTrace,
      );
    }

    return Response<AppAuthHandoffStartResponse>(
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

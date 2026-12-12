//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/choose_account_request.dart';
import 'package:hugo_api/src/model/chooser_challenge.dart';
import 'package:hugo_api/src/model/login_request.dart';
import 'package:hugo_api/src/model/logout_request.dart';
import 'package:hugo_api/src/model/problem.dart';
import 'package:hugo_api/src/model/refresh_session_request.dart';
import 'package:hugo_api/src/model/session.dart';

class AuthApi {

  final Dio _dio;

  const AuthApi(this._dio);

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

}

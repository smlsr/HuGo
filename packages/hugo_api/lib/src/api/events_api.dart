//
// AUTO-GENERATED FILE, DO NOT MODIFY!
//

import 'dart:async';

// ignore: unused_import
import 'dart:convert';
import 'package:hugo_api/src/deserialize.dart';
import 'package:dio/dio.dart';

import 'package:hugo_api/src/model/problem.dart';

class EventsApi {

  final Dio _dio;

  const EventsApi(this._dio);

  /// Open event stream
  /// Upgrades an authenticated client connection to a WebSocket stream for real-time and replayed HUGO domain events (&#x60;api/asyncapi/events.v1.yaml&#x60;).  - Enforced by the shared Casbin enforcer (&#x60;x-authz: {obj: event, act: read}&#x60;)   in domain &#x60;acct:&lt;account_id&gt;&#x60;. Roles &#x60;owner&#x60;, &#x60;admin&#x60;, &#x60;member&#x60;, &#x60;viewer&#x60;,   and &#x60;approver&#x60; are allowed; &#x60;operator&#x60; receives &#x60;403 forbidden&#x60;. - Plain HTTP requests without RFC 6455 WebSocket upgrade headers receive   &#x60;400 Bad Request&#x60; (&#x60;application/problem+json&#x60;, &#x60;code: invalid_request&#x60;,   &#x60;X-Hugo-Version&#x60;, &#x60;X-Hugo-Commit&#x60;). - Addressing another tenant&#39;s account (&#x60;X-Hugo-Account&#x60;, &#x60;account_id&#x60;) or   a cross-tenant &#x60;bot_id&#x60;/&#x60;conversation_id&#x60; query parameter returns   &#x60;404 not_found&#x60; and records a hash-chained refusal audit row omitting   the target name. - Over the upgraded WebSocket, clients send JSON control frames:   - &#x60;subscribe&#x60;: &#x60;{\&quot;type\&quot;:\&quot;subscribe\&quot;,\&quot;bot_id\&quot;:\&quot;...\&quot;,\&quot;conversation_id\&quot;:\&quot;...\&quot;,\&quot;since\&quot;:0}&#x60;     (validated per subscription against Casbin and the caller&#39;s tenant;     subscribing to a bot or conversation owned by another tenant answers     an &#x60;{\&quot;type\&quot;:\&quot;error\&quot;,\&quot;code\&quot;:\&quot;not_found\&quot;,...}&#x60; frame, writes a refusal     audit row omitting the target name, and keeps the socket open).   - &#x60;unsubscribe&#x60;: &#x60;{\&quot;type\&quot;:\&quot;unsubscribe\&quot;,\&quot;bot_id\&quot;:\&quot;...\&quot;,\&quot;conversation_id\&quot;:\&quot;...\&quot;}&#x60;   - &#x60;ping&#x60;: &#x60;{\&quot;type\&quot;:\&quot;ping\&quot;}&#x60; (answered with &#x60;{\&quot;type\&quot;:\&quot;pong\&quot;}&#x60;). - Optional RFC 6455 &#x60;Sec-WebSocket-Protocol&#x60; upgrade headers (single   comma-separated header or repeated header lines) negotiate   &#x60;hugo.events.v1&#x60; when offered. - Each accepted subscription performs a gapless, deduplicated replay of   matching rows from &#x60;device_events&#x60; strictly after &#x60;since&#x60; (integer &#x60;seq&#x60;,   &#x60;&lt;device_id&gt;:&lt;seq&gt;&#x60;, or composite &#x60;[*:&lt;floor&gt;,]&lt;devA&gt;:&lt;seqA&gt;,&lt;devB&gt;:&lt;seqB&gt;&#x60;   cursor) followed by live &#x60;ports.Bus&#x60; fan-out (including &#x60;bot.presence&#x60;   and &#x60;computer.state&#x60; events), then sends a &#x60;subscribed&#x60; frame carrying   the caught-up cursor. - Slow consumers whose outbound send queue saturates are evicted without   blocking other subscribers: the server emits a terminal   &#x60;{\&quot;type\&quot;:\&quot;error\&quot;,\&quot;code\&quot;:\&quot;slow_consumer\&quot;,\&quot;cursor\&quot;:...}&#x60; frame and closes   the WebSocket with code &#x60;4429&#x60; carrying the resumable scalar or   composite per-device cursor so reconnecting with &#x60;since&#x60; resumes without   gaps or duplicates. 
  ///
  /// Parameters:
  /// * [botId] - Optional initial bot ULID scope validated against the caller's active tenant before WebSocket upgrade.
  /// * [conversationId] - Optional initial conversation ULID scope validated against the caller's active tenant before WebSocket upgrade.
  /// * [since] - Optional non-negative replay cursor (`seq` integer, `<device_id>:<seq>`, or composite `[*:<floor>,]<devA>:<seqA>,<devB>:<seqB>`) applied when an initial `bot_id` or `conversation_id` scope is supplied at connect time.
  /// * [cancelToken] - A [CancelToken] that can be used to cancel the operation
  /// * [headers] - Can be used to add additional headers to the request
  /// * [extras] - Can be used to add flags to the request
  /// * [validateStatus] - A [ValidateStatus] callback that can be used to determine request success based on the HTTP status of the response
  /// * [onSendProgress] - A [ProgressCallback] that can be used to get the send progress
  /// * [onReceiveProgress] - A [ProgressCallback] that can be used to get the receive progress
  ///
  /// Returns a [Future]
  /// Throws [DioException] if API call or serialization fails
  Future<Response<void>> openEventStream({ 
    String? botId,
    String? conversationId,
    String? since,
    CancelToken? cancelToken,
    Map<String, dynamic>? headers,
    Map<String, dynamic>? extra,
    ValidateStatus? validateStatus,
    ProgressCallback? onSendProgress,
    ProgressCallback? onReceiveProgress,
  }) async {
    final _path = r'/api/v1/events';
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
      if (conversationId != null) r'conversation_id': conversationId,
      if (since != null) r'since': since,
    };

    final _response = await _dio.request<Object>(
      _path,
      options: _options,
      queryParameters: _queryParameters,
      cancelToken: cancelToken,
      onSendProgress: onSendProgress,
      onReceiveProgress: onReceiveProgress,
    );

    return _response;
  }

}

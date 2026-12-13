import 'dart:async';
import 'dart:math';

import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/hugo_api.dart';
import 'package:hugo_chat/hugo_chat.dart';
import 'package:meta/meta.dart';

import '../../app/auth_state.dart';
import '../../app/logging.dart';
import '../../app/screen_state.dart';
import '../../data/api_provider.dart';
import '../../data/repos/repo_result.dart';
import '../../platform/build_info.dart';

/// Structured telemetry event name for `FL-CHANNELS`.
const String kChannelsLogEvent = 'fl.fl_channels';

/// Minimum and maximum number of bot members allowed in a channel (`DESIGN.md` §17).
const int kMinChannelBotMembers = 2;
const int kMaxChannelBotMembers = 6;

/// Typed gateway wrapping generated [ChannelsApi], [BotsApi], and
/// [ConversationsApi] for `S19` multi-bot channels (`FL-CHANNELS`).
abstract interface class ChannelsGateway {
  Future<Channel> getChannel(String channelId);
  Future<List<Bot>> listBots();
  Future<Channel> updateChannel(
    String channelId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  });
  Future<Channel> putChannelMembers(
    String channelId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  });
  Future<Channel> sendChannelMessage(
    String channelId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  });
  Future<List<HugoChatMessage>> listConversationMessages(
    String conversationId,
  );
}

class ApiChannelsGateway implements ChannelsGateway {
  ApiChannelsGateway({required HugoApi api})
      : _channelsApi = api.getChannelsApi(),
        _botsApi = api.getBotsApi(),
        _conversationsApi = api.getConversationsApi();

  final ChannelsApi _channelsApi;
  final BotsApi _botsApi;
  final ConversationsApi _conversationsApi;

  @override
  Future<Channel> getChannel(String channelId) async {
    try {
      final resp = await _channelsApi.getChannel(channelId: channelId);
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<List<Bot>> listBots() async {
    try {
      final resp = await _botsApi.listBots();
      return List<Bot>.unmodifiable(resp.data?.items ?? const <Bot>[]);
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<Channel> updateChannel(
    String channelId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _channelsApi.updateChannel(
        channelId: channelId,
        requestBody: body,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<Channel> putChannelMembers(
    String channelId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _channelsApi.putChannelMembers(
        channelId: channelId,
        requestBody: body,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<Channel> sendChannelMessage(
    String channelId,
    Map<String, Object?> body, {
    String? idempotencyKey,
  }) async {
    try {
      final resp = await _channelsApi.sendChannelMessage(
        channelId: channelId,
        requestBody: body,
        idempotencyKey: resolveIdempotencyKey(idempotencyKey),
      );
      return resp.data!;
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  @override
  Future<List<HugoChatMessage>> listConversationMessages(
    String conversationId,
  ) async {
    try {
      final resp = await _conversationsApi.listMessages(
        conversationId: conversationId,
      );
      final rawExtra = resp.extra[kRawMessageItemsExtraKey];
      if (rawExtra is List && rawExtra.isNotEmpty) {
        final decoded = <HugoChatMessage>[];
        for (final raw in rawExtra) {
          if (raw is! Map) continue;
          final map = Map<String, Object?>.from(raw);
          final id = (map['id'] as String?) ?? '';
          if (id.isEmpty) continue;
          final roleStr = ((map['role'] as String?) ?? 'assistant').toLowerCase();
          final role = roleStr == 'user'
              ? HugoMessageRole.user
              : (roleStr == 'system'
                  ? HugoMessageRole.system
                  : HugoMessageRole.assistant);
          final sender = (map['sender_name'] as String?) ??
              (map['bot_name'] as String?) ??
              (role == HugoMessageRole.user ? 'You' : 'Bot');
          final text = _extractText(map['blocks'], map['text'] ?? map['title']);
          decoded.add(
            HugoChatMessage(
              id: id,
              role: role,
              senderName: sender,
              text: text,
            ),
          );
        }
        if (decoded.isNotEmpty) {
          return List<HugoChatMessage>.unmodifiable(decoded);
        }
      }
      final items = resp.data?.items ?? const <Conversation>[];
      return List<HugoChatMessage>.unmodifiable(
        items
            .where((c) => c.id != null && c.id!.isNotEmpty)
            .map(
              (c) => HugoChatMessage(
                id: c.id!,
                role: (c.kind ?? '') == 'user'
                    ? HugoMessageRole.user
                    : HugoMessageRole.assistant,
                senderName: (c.kind ?? '') == 'user' ? 'You' : 'Bot',
                text: c.title ?? '',
              ),
            ),
      );
    } on DioException catch (err) {
      throw HugoApiException.fromDio(err);
    }
  }

  static String _extractText(Object? rawBlocks, Object? fallback) {
    if (rawBlocks is List) {
      final parts = <String>[];
      for (final item in rawBlocks) {
        if (item is Map && item['text'] is String) {
          parts.add(item['text'] as String);
        }
      }
      if (parts.isNotEmpty) return parts.join('\n');
    }
    return fallback is String ? fallback : '';
  }
}

final channelsGatewayProvider = Provider<ChannelsGateway>(
  (ref) => ApiChannelsGateway(api: ref.watch(hugoApiProvider)),
);

/// Extracts `@bot` mentions from a channel message draft.
List<String> extractBotMentions(String text, List<Bot> bots) {
  final matches = RegExp(r'@([a-zA-Z0-9_-]+)').allMatches(text);
  final seen = <String>{};
  final mentionedIds = <String>[];
  for (final match in matches) {
    final token = (match.group(1) ?? '').toLowerCase();
    for (final bot in bots) {
      final botId = bot.id ?? '';
      final name = (bot.name ?? '').toLowerCase();
      if (botId.isEmpty) continue;
      if ((name == token || botId.toLowerCase() == token) &&
          seen.add(botId)) {
        mentionedIds.add(botId);
      }
    }
  }
  return List<String>.unmodifiable(mentionedIds);
}

/// Immutable view state for `S19` Channel screen (`FL-CHANNELS`).
@immutable
class ChannelState {
  const ChannelState({
    required this.channelId,
    this.status = HugoScreenStatus.loading,
    this.channel,
    this.bots = const <Bot>[],
    this.messages = const <HugoChatMessage>[],
    this.draftBotIds = const <String>[],
    this.draftRouting = 'auto',
    this.draftLeadBotId,
    this.busyAction,
    this.feedbackMessage,
    this.errorMessage,
  });

  final String channelId;
  final HugoScreenStatus status;
  final Channel? channel;
  final List<Bot> bots;
  final List<HugoChatMessage> messages;
  final List<String> draftBotIds;
  final String draftRouting;
  final String? draftLeadBotId;
  final String? busyAction;
  final String? feedbackMessage;
  final String? errorMessage;

  bool get isBusy => busyAction != null;

  bool get hasValidBotCount =>
      draftBotIds.length >= kMinChannelBotMembers &&
      draftBotIds.length <= kMaxChannelBotMembers;

  List<String> get activeBotIds {
    final members = channel?.members ?? const <ChannelMember>[];
    return members
        .where((m) => m.memberKind == ChannelMemberMemberKindEnum.bot)
        .map((m) => m.memberId)
        .toList(growable: false);
  }

  String botDisplayName(String botId) {
    for (final bot in bots) {
      if (bot.id == botId) {
        return bot.name ?? botId;
      }
    }
    return botId;
  }

  ChannelState copyWith({
    HugoScreenStatus? status,
    Channel? channel,
    bool clearChannel = false,
    List<Bot>? bots,
    List<HugoChatMessage>? messages,
    List<String>? draftBotIds,
    String? draftRouting,
    String? draftLeadBotId,
    bool clearLeadBot = false,
    String? busyAction,
    bool clearBusy = false,
    String? feedbackMessage,
    bool clearFeedback = false,
    String? errorMessage,
    bool clearError = false,
  }) {
    return ChannelState(
      channelId: channelId,
      status: status ?? this.status,
      channel: clearChannel ? null : (channel ?? this.channel),
      bots: bots ?? this.bots,
      messages: messages ?? this.messages,
      draftBotIds: draftBotIds ?? this.draftBotIds,
      draftRouting: draftRouting ?? this.draftRouting,
      draftLeadBotId:
          clearLeadBot ? null : (draftLeadBotId ?? this.draftLeadBotId),
      busyAction: clearBusy ? null : (busyAction ?? this.busyAction),
      feedbackMessage: clearFeedback
          ? null
          : (feedbackMessage ?? this.feedbackMessage),
      errorMessage: clearError ? null : (errorMessage ?? this.errorMessage),
    );
  }
}

/// Riverpod controller backing `S19` Channel (`FL-CHANNELS`).
class ChannelController extends Notifier<ChannelState> {
  ChannelController(this.channelId);

  final String channelId;
  final Random _random = Random.secure();

  @override
  ChannelState build() {
    ref.listen<ConnectivityStatus>(
      connectivityStatusProvider,
      (ConnectivityStatus? prev, ConnectivityStatus next) {
        if (!ref.mounted) return;
        if (next == ConnectivityStatus.offline &&
            (state.status == HugoScreenStatus.ready ||
                state.status == HugoScreenStatus.empty)) {
          state = state.copyWith(status: HugoScreenStatus.offline);
        } else if (next == ConnectivityStatus.online &&
            state.status == HugoScreenStatus.offline) {
          unawaited(load());
        }
      },
    );

    Future<void>.microtask(() {
      if (ref.mounted) {
        unawaited(load());
      }
    });
    return ChannelState(
      channelId: channelId,
      status: HugoScreenStatus.loading,
    );
  }

  Future<void> load() async {
    state = state.copyWith(
      status: HugoScreenStatus.loading,
      clearError: true,
    );
    final gateway = ref.read(channelsGatewayProvider);
    final connectivity = ref.read(connectivityStatusProvider);

    try {
      final results = await Future.wait<Object>(<Future<Object>>[
        gateway.getChannel(channelId),
        gateway.listBots(),
      ]);
      if (!ref.mounted) return;

      final channel = results[0] as Channel;
      final bots = results[1] as List<Bot>;
      List<HugoChatMessage> messages = const <HugoChatMessage>[];
      final convId = channel.conversationId;
      if (convId != null && convId.isNotEmpty) {
        try {
          messages = await gateway.listConversationMessages(convId);
        } catch (_) {
          messages = const <HugoChatMessage>[];
        }
      }
      if (!ref.mounted) return;

      final memberBotIds = (channel.members ?? const <ChannelMember>[])
          .where((m) => m.memberKind == ChannelMemberMemberKindEnum.bot)
          .map((m) => m.memberId)
          .toList(growable: false);

      final isEmpty = (channel.id ?? '').isEmpty &&
          memberBotIds.isEmpty &&
          messages.isEmpty;

      final nextStatus = connectivity == ConnectivityStatus.offline
          ? HugoScreenStatus.offline
          : (isEmpty ? HugoScreenStatus.empty : HugoScreenStatus.ready);

      state = state.copyWith(
        status: nextStatus,
        channel: channel,
        bots: bots,
        messages: messages,
        draftBotIds: memberBotIds,
        draftRouting: channel.routing ?? 'auto',
        draftLeadBotId: channel.leadBotId ??
            (memberBotIds.isNotEmpty ? memberBotIds.first : null),
      );
      _log('channel_loaded', msg: 'channel details loaded');
    } catch (err) {
      if (!ref.mounted) return;
      final offline = isNetworkOfflineError(err) ||
          ref.read(connectivityStatusProvider) == ConnectivityStatus.offline;
      state = state.copyWith(
        status: offline ? HugoScreenStatus.offline : HugoScreenStatus.error,
        errorMessage: _formatError(err),
      );
      _log(
        offline ? 'channel_load_offline' : 'channel_load_error',
        level: 'warn',
        msg: 'failed to load channel',
      );
    }
  }

  void toggleDraftBot(String botId) {
    final next = List<String>.from(state.draftBotIds);
    if (next.contains(botId)) {
      next.remove(botId);
    } else {
      next.add(botId);
    }
    var lead = state.draftLeadBotId;
    if (lead != null && !next.contains(lead)) {
      lead = next.isNotEmpty ? next.first : null;
    } else if (lead == null && next.isNotEmpty) {
      lead = next.first;
    }
    state = state.copyWith(
      draftBotIds: List<String>.unmodifiable(next),
      draftLeadBotId: lead,
      clearLeadBot: lead == null,
      clearError: true,
    );
  }

  Future<void> saveMembers() async {
    if (state.isBusy) return;
    if (state.draftBotIds.length < kMinChannelBotMembers ||
        state.draftBotIds.length > kMaxChannelBotMembers) {
      state = state.copyWith(
        errorMessage:
            'Channels require between $kMinChannelBotMembers and $kMaxChannelBotMembers bot members (selected: ${state.draftBotIds.length}).',
      );
      return;
    }

    state = state.copyWith(
      busyAction: 'members',
      clearError: true,
      clearFeedback: true,
    );
    final existingUsers = (state.channel?.members ?? const <ChannelMember>[])
        .where((m) => m.memberKind == ChannelMemberMemberKindEnum.user)
        .map(
          (m) => <String, Object?>{
            'member_kind': 'user',
            'member_id': m.memberId,
          },
        );
    final botEntries = state.draftBotIds.map(
      (id) => <String, Object?>{
        'member_kind': 'bot',
        'member_id': id,
      },
    );

    final isLeadRouting =
        (state.channel?.routing ?? state.draftRouting) == 'lead';
    String? effectiveLead;
    if (isLeadRouting) {
      if (state.draftLeadBotId != null &&
          state.draftBotIds.contains(state.draftLeadBotId)) {
        effectiveLead = state.draftLeadBotId;
      } else if (state.channel?.leadBotId != null &&
          state.draftBotIds.contains(state.channel!.leadBotId)) {
        effectiveLead = state.channel!.leadBotId;
      } else if (state.draftBotIds.isNotEmpty) {
        effectiveLead = state.draftBotIds.first;
      }
    }

    try {
      final updated = await ref.read(channelsGatewayProvider).putChannelMembers(
            channelId,
            <String, Object?>{
              'members': <Map<String, Object?>>[
                ...botEntries,
                ...existingUsers,
              ],
              if (state.channel?.version != null)
                'version': state.channel!.version,
              if (isLeadRouting && effectiveLead != null)
                'lead_bot_id': effectiveLead,
            },
            idempotencyKey: resolveIdempotencyKey(null),
          );
      if (!ref.mounted) return;
      final persistedBotIds = (updated.members ?? const <ChannelMember>[])
          .where((m) => m.memberKind == ChannelMemberMemberKindEnum.bot)
          .map((m) => m.memberId)
          .toList(growable: false);
      final nextLead = updated.leadBotId ??
          effectiveLead ??
          (persistedBotIds.isNotEmpty ? persistedBotIds.first : null);

      state = state.copyWith(
        channel: updated,
        draftBotIds:
            persistedBotIds.isNotEmpty ? persistedBotIds : state.draftBotIds,
        draftLeadBotId: nextLead,
        clearLeadBot: nextLead == null,
        clearBusy: true,
        feedbackMessage:
            'Saved ${(persistedBotIds.isNotEmpty ? persistedBotIds : state.draftBotIds).length} bot members.',
      );
      _log('channel_members_saved', msg: 'channel members updated');
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        clearBusy: true,
        errorMessage: _formatError(err),
      );
    }
  }

  Future<void> setRoutingMode(String mode, {String? leadBotId}) async {
    if (state.isBusy) return;
    final normalized = mode == 'lead' ? 'lead' : 'auto';
    final savedBots = state.activeBotIds;
    String? effectiveLead;
    if (normalized == 'lead') {
      if (leadBotId != null && leadBotId.isNotEmpty) {
        if (savedBots.isNotEmpty && !savedBots.contains(leadBotId)) {
          state = state.copyWith(
            errorMessage:
                'Save channel members before assigning that bot as lead.',
          );
          return;
        }
        effectiveLead = leadBotId;
      } else if (state.draftLeadBotId != null &&
          (savedBots.isEmpty || savedBots.contains(state.draftLeadBotId))) {
        effectiveLead = state.draftLeadBotId;
      } else if (savedBots.isNotEmpty) {
        effectiveLead = savedBots.first;
      } else if (state.draftBotIds.isNotEmpty) {
        effectiveLead = state.draftBotIds.first;
      }
    }

    if (normalized == 'lead' &&
        (effectiveLead == null || effectiveLead.isEmpty)) {
      state = state.copyWith(
        errorMessage: 'Select a lead bot before switching to lead routing.',
      );
      return;
    }

    state = state.copyWith(
      busyAction: 'routing',
      clearError: true,
      clearFeedback: true,
    );
    final payload = <String, Object?>{
      'routing': normalized,
      if (normalized == 'lead') 'lead_bot_id': effectiveLead,
      if (state.channel?.version != null) 'version': state.channel!.version,
    };

    try {
      final updated = await ref.read(channelsGatewayProvider).updateChannel(
            channelId,
            payload,
            idempotencyKey: resolveIdempotencyKey(null),
          );
      if (!ref.mounted) return;
      state = state.copyWith(
        channel: updated,
        draftRouting: updated.routing ?? normalized,
        draftLeadBotId: updated.leadBotId ?? effectiveLead,
        clearLeadBot: normalized != 'lead',
        clearBusy: true,
        feedbackMessage: normalized == 'lead'
            ? 'Routing set to Lead (${state.botDisplayName(updated.leadBotId ?? effectiveLead!)}).'
            : 'Routing set to Auto.',
      );
      _log('channel_routing_updated', msg: 'channel routing mode updated');
    } catch (err) {
      if (!ref.mounted) return;
      state = state.copyWith(
        clearBusy: true,
        errorMessage: _formatError(err),
      );
    }
  }

  Future<bool> sendMessage(String rawText) async {
    final text = rawText.trim();
    if (text.isEmpty || state.isBusy) return false;

    final priorIds = <String>{for (final m in state.messages) m.id};

    state = state.copyWith(
      busyAction: 'send',
      clearError: true,
      clearFeedback: true,
    );
    final mentions = extractBotMentions(text, state.bots);

    try {
      final result = await ref.read(channelsGatewayProvider).sendChannelMessage(
            channelId,
            <String, Object?>{
              'text': text,
              if (mentions.isNotEmpty) 'mentions': mentions,
            },
            idempotencyKey: resolveIdempotencyKey(null),
          );
      if (!ref.mounted) return false;

      final convId = result.conversationId ?? state.channel?.conversationId;
      List<HugoChatMessage> nextMessages;
      if (convId != null && convId.isNotEmpty) {
        try {
          nextMessages = await ref
              .read(channelsGatewayProvider)
              .listConversationMessages(convId);
        } catch (_) {
          nextMessages = const <HugoChatMessage>[];
        }
      } else {
        nextMessages = const <HugoChatMessage>[];
      }

      if (!ref.mounted) return false;
      final base = nextMessages.isNotEmpty ? nextMessages : state.messages;
      final sentId = result.messageId;
      final present = (sentId != null && sentId.isNotEmpty)
          ? base.any((m) => m.id == sentId)
          : base.any(
              (m) =>
                  !priorIds.contains(m.id) &&
                  m.role == HugoMessageRole.user &&
                  m.text == text,
            );
      if (present) {
        nextMessages = List<HugoChatMessage>.unmodifiable(base);
      } else {
        final msgId = (sentId != null && sentId.isNotEmpty)
            ? sentId
            : 'msg_${DateTime.now().microsecondsSinceEpoch}';
        final routedBot = _resolveTargetBotName(mentions);
        final appended = <HugoChatMessage>[
          ...base,
          HugoChatMessage(
            id: msgId,
            role: HugoMessageRole.user,
            senderName: 'You',
            text: text,
          ),
          if (result.queued == true)
            HugoChatMessage(
              id: '${msgId}_queued',
              role: HugoMessageRole.system,
              senderName: routedBot,
              text: 'Queued for delivery when $routedBot comes online.',
            )
          else
            HugoChatMessage(
              id: '${msgId}_ack',
              role: HugoMessageRole.assistant,
              senderName: routedBot,
              text: 'Routed to $routedBot${result.runId != null ? ' (run ${result.runId})' : ''}.',
            ),
        ];
        nextMessages = List<HugoChatMessage>.unmodifiable(appended);
      }

      state = state.copyWith(
        status: HugoScreenStatus.ready,
        channel: state.channel?.copyWith(
              queued: result.queued,
              messageId: result.messageId,
              runId: result.runId,
            ) ??
            result,
        messages: nextMessages,
        clearBusy: true,
        feedbackMessage: result.queued == true
            ? 'Message queued while bot device is offline.'
            : 'Message delivered to channel.',
      );
      _log(
        'channel_message_sent',
        msg: 'channel message posted',
        runId: result.runId ?? '',
      );
      return true;
    } catch (err) {
      if (!ref.mounted) return false;
      state = state.copyWith(
        clearBusy: true,
        errorMessage: _formatError(err),
      );
      return false;
    }
  }

  String _resolveTargetBotName(List<String> mentionedBotIds) {
    if (mentionedBotIds.isNotEmpty) {
      return mentionedBotIds.map(state.botDisplayName).join(', ');
    }
    if (state.draftRouting == 'lead' && state.draftLeadBotId != null) {
      return state.botDisplayName(state.draftLeadBotId!);
    }
    if (state.activeBotIds.isNotEmpty) {
      return state.botDisplayName(state.activeBotIds.first);
    }
    return 'Channel bots';
  }

  void _log(
    String outcome, {
    required String msg,
    String level = 'info',
    String runId = '',
  }) {
    final buildInfo = ref.read(buildInfoProvider);
    final auth = ref.read(authStateProvider);
    ref.read(hugoShellLoggerProvider).emit(
          HugoShellLogRecord(
            ts: DateTime.now().toUtc(),
            level: level,
            msg: msg,
            event: kChannelsLogEvent,
            service: HugoShellLogRecord.serviceName,
            version: buildInfo.version,
            commit: buildInfo.commit,
            traceId: _hexId(16),
            spanId: _hexId(8),
            accountId: auth.accountId,
            botId: state.draftLeadBotId ?? '',
            runId: runId,
            outcome: outcome,
          ),
        );
  }

  String _hexId(int byteLength) {
    final buffer = StringBuffer();
    for (var i = 0; i < byteLength; i++) {
      buffer.write(_random.nextInt(256).toRadixString(16).padLeft(2, '0'));
    }
    return buffer.toString();
  }

  String _formatError(Object err) {
    if (err is HugoApiException) return err.message;
    return err.toString();
  }
}

final channelControllerProvider = NotifierProvider.autoDispose
    .family<ChannelController, ChannelState, String>(
  ChannelController.new,
);

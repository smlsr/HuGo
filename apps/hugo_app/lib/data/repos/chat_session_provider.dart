import 'dart:async';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:hugo_api/events.gen.dart';

import '../../realtime/event_stream.dart';
import 'conversation_repository.dart';
import 'repo_result.dart';

/// Controls whether [chatSessionProvider] automatically subscribes to the
/// live WebSocket [runEventsProvider] stream alongside cache-first message loads.
final chatSessionRealtimeEnabledProvider = Provider<bool>((ref) => true);

/// Combines cache-first-then-network message hydration with live [HugoEvent]
/// reduction for a single conversation (`docs/spec/DESIGN.md`, `FL-CHAT`).
class ChatSessionController extends Notifier<AsyncValue<RunStreamState>> {
  ChatSessionController(this.conversationId);

  final String conversationId;
  StreamSubscription<CachedSnapshot<List<ChatMessageItem>>>? _messagesSub;

  @override
  AsyncValue<RunStreamState> build() {
    ref.onDispose(() {
      unawaited(_messagesSub?.cancel());
      _messagesSub = null;
    });

    if (ref.watch(chatSessionRealtimeEnabledProvider)) {
      ref.listen<AsyncValue<HugoEvent>>(
        runEventsProvider(conversationId),
        (previous, next) {
          next.whenData(applyEvent);
        },
      );
    }

    _subscribeMessages();
    return const AsyncValue<RunStreamState>.loading();
  }

  void _subscribeMessages() {
    unawaited(_messagesSub?.cancel());
    final repo = ref.read(conversationRepositoryProvider);
    _messagesSub = repo.watchMessages(conversationId).listen(
      (snapshot) {
        final current =
            state.value ?? RunStreamState.initial(conversationId);
        state = AsyncValue<RunStreamState>.data(
          current.mergeMessages(
            snapshot.data,
            isOffline: snapshot.isOffline,
            offlineBanner: snapshot.isOffline
                ? RunStreamState.defaultOfflineBanner
                : null,
            lastSyncedAt: snapshot.lastSyncedAt,
          ),
        );
      },
      onError: (Object error, StackTrace stackTrace) {
        state = AsyncValue<RunStreamState>.error(error, stackTrace);
      },
    );
  }

  void applyEvent(HugoEvent event) {
    final current = state.value ?? RunStreamState.initial(conversationId);
    state = AsyncValue<RunStreamState>.data(current.reduce(event));
  }

  void refresh() {
    _subscribeMessages();
  }
}

final chatSessionProvider = NotifierProvider.family<ChatSessionController,
    AsyncValue<RunStreamState>, String>(
  ChatSessionController.new,
);

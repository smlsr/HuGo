import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';
import 'package:uuid/uuid.dart';

import '../../app/router.dart';

/// Canonical mobile OS shortcut actions exposed via iOS Siri / App Intents
/// and Android Google Assistant App Actions / ShortcutManager.
enum HugoShortcutAction {
  askBot('ask_bot'),
  openApprovals('open_approvals'),
  runRoutine('run_routine'),
  voiceToBot('voice_to_bot');

  const HugoShortcutAction(this.wireName);

  final String wireName;

  static HugoShortcutAction? fromWire(String? raw) {
    for (final value in values) {
      if (value.wireName == raw) return value;
    }
    return null;
  }
}

/// Incoming shortcut invocation payload from Siri / App Intents or Android.
@immutable
class HugoShortcutInvocation {
  const HugoShortcutInvocation({
    required this.action,
    this.botId,
    this.routineId,
    this.prompt,
  });

  final HugoShortcutAction action;
  final String? botId;
  final String? routineId;
  final String? prompt;
}

/// Platform speech recognition adapter for Voice-to-Bot dictation.
abstract interface class HugoVoiceAdapter {
  Future<bool> hasMicrophonePermission();
  Future<String?> captureUtterance({String? locale});
}

class MethodChannelHugoVoiceAdapter implements HugoVoiceAdapter {
  MethodChannelHugoVoiceAdapter({MethodChannel? channel})
      : _channel = channel ?? const MethodChannel('ai.hugo.app/mobile_voice');

  final MethodChannel _channel;

  @override
  Future<bool> hasMicrophonePermission() async {
    final granted =
        await _channel.invokeMethod<bool>('hasMicrophonePermission');
    return granted ?? false;
  }

  @override
  Future<String?> captureUtterance({String? locale}) async {
    return _channel.invokeMethod<String>('captureUtterance', <String, Object?>{
      'locale': ?locale,
    });
  }
}

class FakeHugoVoiceAdapter implements HugoVoiceAdapter {
  FakeHugoVoiceAdapter({this.permissionGranted = true, this.nextUtterance});

  bool permissionGranted;
  String? nextUtterance;
  int captureCalls = 0;

  @override
  Future<bool> hasMicrophonePermission() async => permissionGranted;

  @override
  Future<String?> captureUtterance({String? locale}) async {
    captureCalls += 1;
    return nextUtterance;
  }
}

typedef SendPromptToBotFn = Future<String> Function({
  required String botId,
  required String prompt,
  required String idempotencyKey,
});
typedef TriggerRoutineFn = Future<void> Function({
  required String routineId,
  required String idempotencyKey,
});

/// Coordinates iOS App Intents, Android Shortcuts, and Voice-to-Bot dictation.
class HugoShortcutsVoiceController {
  HugoShortcutsVoiceController({
    required this.voiceAdapter,
    required this.defaultBotId,
    required this.sendPromptToBot,
    required this.triggerRoutine,
    required this.onNavigate,
    String Function()? idempotencyKeyGenerator,
  }) : _nextNonce = idempotencyKeyGenerator ?? _defaultUuid.v4;

  static const Uuid _defaultUuid = Uuid();

  final HugoVoiceAdapter voiceAdapter;
  final String defaultBotId;
  final SendPromptToBotFn sendPromptToBot;
  final TriggerRoutineFn triggerRoutine;
  final void Function(String route) onNavigate;
  final String Function() _nextNonce;

  static const int _maxIdempotencyKeyLength = 128;

  String _boundedKey(String prefix, String target, String nonce) {
    final full = '$prefix:$target:$nonce';
    if (full.length <= _maxIdempotencyKeyLength) return full;
    final room = _maxIdempotencyKeyLength - prefix.length - nonce.length - 2;
    if (room > 0) {
      return '$prefix:${target.substring(0, room)}:$nonce';
    }
    return full.substring(0, _maxIdempotencyKeyLength);
  }

  /// Dispatches a Siri / Google Assistant shortcut invocation.
  /// Generates a unique per-invocation `Idempotency-Key` (<= 128 chars) when
  /// [idempotencyKey] is omitted so repeating the same shortcut triggers a fresh run.
  Future<String?> handleShortcut(
    HugoShortcutInvocation invocation, {
    String? idempotencyKey,
  }) async {
    switch (invocation.action) {
      case HugoShortcutAction.openApprovals:
        onNavigate(HugoRoutes.approvals);
        return HugoRoutes.approvals;
      case HugoShortcutAction.askBot:
        final botId = (invocation.botId?.trim().isNotEmpty ?? false)
            ? invocation.botId!.trim()
            : defaultBotId;
        final prompt = invocation.prompt?.trim() ?? '';
        if (prompt.isEmpty) {
          final route = HugoRoutes.botPanelPath(botId);
          onNavigate(route);
          return route;
        }
        final convId = await sendPromptToBot(
          botId: botId,
          prompt: prompt,
          idempotencyKey:
              idempotencyKey ?? _boundedKey('shortcut:ask', botId, _nextNonce()),
        );
        final route = HugoRoutes.chatPath(botId, convId);
        onNavigate(route);
        return route;
      case HugoShortcutAction.runRoutine:
        final routineId = invocation.routineId?.trim() ?? '';
        if (routineId.isEmpty) {
          return null;
        }
        await triggerRoutine(
          routineId: routineId,
          idempotencyKey: idempotencyKey ??
              _boundedKey('shortcut:routine', routineId, _nextNonce()),
        );
        onNavigate(HugoRoutes.routines);
        return HugoRoutes.routines;
      case HugoShortcutAction.voiceToBot:
        final botId = (invocation.botId?.trim().isNotEmpty ?? false)
            ? invocation.botId!.trim()
            : defaultBotId;
        return dictateToBot(botId: botId, idempotencyKey: idempotencyKey);
    }
  }

  /// Captures speech via the native recognizer and forwards it to [botId].
  Future<String?> dictateToBot({
    String? botId,
    String? locale,
    String? idempotencyKey,
  }) async {
    final granted = await voiceAdapter.hasMicrophonePermission();
    if (!granted) {
      return null;
    }
    final utterance = (await voiceAdapter.captureUtterance(locale: locale))?.trim();
    if (utterance == null || utterance.isEmpty) {
      return null;
    }
    final targetBotId = (botId?.trim().isNotEmpty ?? false)
        ? botId!.trim()
        : defaultBotId;
    final convId = await sendPromptToBot(
      botId: targetBotId,
      prompt: utterance,
      idempotencyKey:
          idempotencyKey ?? _boundedKey('voice', targetBotId, _nextNonce()),
    );
    final route = HugoRoutes.chatPath(targetBotId, convId);
    onNavigate(route);
    return route;
  }
}

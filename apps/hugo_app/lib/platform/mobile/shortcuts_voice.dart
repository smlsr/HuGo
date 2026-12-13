import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';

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
  });

  final HugoVoiceAdapter voiceAdapter;
  final String defaultBotId;
  final SendPromptToBotFn sendPromptToBot;
  final TriggerRoutineFn triggerRoutine;
  final void Function(String route) onNavigate;

  /// Dispatches a Siri / Google Assistant shortcut invocation.
  Future<String?> handleShortcut(
    HugoShortcutInvocation invocation, {
    String? idempotencyKey,
  }) async {
    switch (invocation.action) {
      case HugoShortcutAction.openApprovals:
        onNavigate('/approvals');
        return '/approvals';
      case HugoShortcutAction.askBot:
        final botId = (invocation.botId?.trim().isNotEmpty ?? false)
            ? invocation.botId!.trim()
            : defaultBotId;
        final prompt = invocation.prompt?.trim() ?? '';
        if (prompt.isEmpty) {
          final route = '/bots/$botId';
          onNavigate(route);
          return route;
        }
        final convId = await sendPromptToBot(
          botId: botId,
          prompt: prompt,
          idempotencyKey:
              idempotencyKey ?? 'shortcut:ask:$botId:${prompt.hashCode}',
        );
        final route = '/bots/$botId/c/$convId';
        onNavigate(route);
        return route;
      case HugoShortcutAction.runRoutine:
        final routineId = invocation.routineId?.trim() ?? '';
        if (routineId.isEmpty) {
          return null;
        }
        await triggerRoutine(
          routineId: routineId,
          idempotencyKey: idempotencyKey ?? 'shortcut:routine:$routineId',
        );
        const route = '/routines';
        onNavigate(route);
        return route;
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
          idempotencyKey ?? 'voice:$targetBotId:${utterance.hashCode}',
    );
    final route = '/bots/$targetBotId/c/$convId';
    onNavigate(route);
    return route;
  }
}

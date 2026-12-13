import 'dart:async';

import 'package:flutter_test/flutter_test.dart';
import 'package:hugo_attention/hugo_attention.dart';
import 'package:hugo_app/platform/mobile/mobile.dart';

class _DelayedBiometricAdapter extends FakeHugoBiometricPasskeyAdapter {
  Completer<HugoVaultAuthResult>? completer;

  @override
  Future<HugoVaultAuthResult> authenticateBiometric({required String reason}) {
    final c = Completer<HugoVaultAuthResult>();
    completer = c;
    return c.future;
  }
}

void main() {
  group('MOB-NATIVE Widgets, Shortcuts, Voice-to-Bot, and Biometric/Passkey Vault', () {
    test('WidgetKit/AppWidget and ActivityKit Live Activity lifecycle and logout cleanup', () async {
      final adapter = FakeHugoMobileWidgetsAdapter();
      final ctrl = HugoMobileWidgetsController(adapter: adapter);

      final snap = computeAttentionState(
        const AttentionSignals(
          pendingApprovals: 1,
          activeRuns: 1,
          targets: <AttentionTarget>[
            AttentionTarget(
              kind: AttentionTargetKind.approval,
              id: 'app-1',
              route: '/approvals/app-1',
            ),
          ],
        ),
      );
      final data = await ctrl.syncHomeWidget(snap);
      expect(data.attentionState, AttentionState.attentionNeeded);
      expect(data.statusLabel, 'Needs input');
      expect(data.primaryRoute, '/approvals?approval_id=app-1');

      await ctrl.updateRunLiveActivity(
        runId: 'run-1',
        botId: 'atlas',
        botName: 'Atlas',
        conversationId: 'conv-1',
        stepTitle: 'Drafting report',
        snapshot: snap,
        progress: 0.5,
      );
      expect(adapter.activeLiveActivities.containsKey('run-1'), isTrue);

      await ctrl.clearAllOnLogout();
      expect(adapter.activeLiveActivities, isEmpty);
      expect(adapter.endedRunIds, contains('run-1'));
      expect(adapter.widgetUpdates.last.attentionState, AttentionState.idle);
    });

    test('Siri / Google Assistant Shortcuts and Voice-to-Bot send prompts with Idempotency-Key', () async {
      final voice = FakeHugoVoiceAdapter(
        permissionGranted: true,
        nextUtterance: 'Summarize my open pull requests',
      );
      final prompts = <(String, String, String)>[];
      final routines = <(String, String)>[];
      final routes = <String>[];

      final ctrl = HugoShortcutsVoiceController(
        voiceAdapter: voice,
        defaultBotId: '01JBOT_ATLAS',
        sendPromptToBot: ({
          required botId,
          required prompt,
          required idempotencyKey,
        }) async {
          prompts.add((botId, prompt, idempotencyKey));
          return '01JCONV_VOICE';
        },
        triggerRoutine: ({required routineId, required idempotencyKey}) async {
          routines.add((routineId, idempotencyKey));
        },
        onNavigate: routes.add,
      );

      final askRoute = await ctrl.handleShortcut(
        const HugoShortcutInvocation(
          action: HugoShortcutAction.askBot,
          prompt: 'Check CI status',
        ),
      );
      expect(askRoute, '/bots/01JBOT_ATLAS/c/01JCONV_VOICE');
      expect(prompts.single.$2, 'Check CI status');

      final voiceRoute = await ctrl.handleShortcut(
        const HugoShortcutInvocation(action: HugoShortcutAction.voiceToBot),
      );
      expect(voiceRoute, '/bots/01JBOT_ATLAS/c/01JCONV_VOICE');
      expect(prompts.last.$2, 'Summarize my open pull requests');
      expect(voice.captureCalls, 1);

      final routineRoute = await ctrl.handleShortcut(
        const HugoShortcutInvocation(
          action: HugoShortcutAction.runRoutine,
          routineId: '01JRTN_DAILY',
        ),
      );
      expect(routineRoute, '/routines');
      expect(routines.single.$1, '01JRTN_DAILY');
    });

    test('Biometric and Passkey Vault unlock honors TTL, fallback, and immediate logout lock', () async {
      var now = DateTime.utc(2026, 12, 12, 18, 0, 0);
      final adapter = FakeHugoBiometricPasskeyAdapter(
        biometricAvailable: true,
        passkeyAvailable: true,
      );
      final ctrl = HugoBiometricVaultController(
        adapter: adapter,
        unlockTtl: const Duration(minutes: 5),
        clock: () => now,
      );

      expect(ctrl.isUnlocked, isFalse);

      // 1. Unlock with Face ID / BiometricPrompt.
      final bioRes = await ctrl.unlock(rpId: 'hugo.ai', challenge: 'chg-1');
      expect(bioRes.authenticated, isTrue);
      expect(ctrl.isUnlocked, isTrue);
      expect(ctrl.lastUnlockMethod, HugoVaultUnlockMethod.biometric);

      // 2. Auto-locks after TTL expires.
      now = now.add(const Duration(minutes: 6));
      expect(ctrl.isUnlocked, isFalse);

      // 3. Falls back to Passkey when biometrics unavailable.
      adapter.biometricAvailable = false;
      final pkRes = await ctrl.unlock(rpId: 'hugo.ai', challenge: 'chg-2');
      expect(pkRes.authenticated, isTrue);
      expect(ctrl.isUnlocked, isTrue);
      expect(ctrl.lastUnlockMethod, HugoVaultUnlockMethod.passkey);

      // 4. Immediate lock on logout.
      ctrl.lock();
      expect(ctrl.isUnlocked, isFalse);
      expect(ctrl.lastUnlockMethod, isNull);
    });

    test('Bugbot R1 (#26, #29, #33): unique shortcut/voice idempotency keys, /panel fallback, and lock-epoch race safety', () async {
      final voice = FakeHugoVoiceAdapter(permissionGranted: true, nextUtterance: 'Run daily check');
      final keys = <String>[];
      final routes = <String>[];
      final ctrl = HugoShortcutsVoiceController(
        voiceAdapter: voice,
        defaultBotId: 'atlas',
        sendPromptToBot: ({required botId, required prompt, required idempotencyKey}) async {
          keys.add(idempotencyKey);
          return 'conv-1';
        },
        triggerRoutine: ({required routineId, required idempotencyKey}) async {
          keys.add(idempotencyKey);
        },
        onNavigate: routes.add,
      );

      // #26: empty askBot navigates to real /bots/:botId/panel route.
      final panelRoute = await ctrl.handleShortcut(
        const HugoShortcutInvocation(action: HugoShortcutAction.askBot, botId: 'atlas'),
      );
      expect(panelRoute, '/bots/atlas/panel');

      // #29: repeated identical prompts & routines emit distinct <=128 char idempotency keys.
      await ctrl.handleShortcut(const HugoShortcutInvocation(action: HugoShortcutAction.askBot, prompt: 'ping'));
      await ctrl.handleShortcut(const HugoShortcutInvocation(action: HugoShortcutAction.askBot, prompt: 'ping'));
      await ctrl.handleShortcut(const HugoShortcutInvocation(action: HugoShortcutAction.runRoutine, routineId: 'r1'));
      await ctrl.handleShortcut(const HugoShortcutInvocation(action: HugoShortcutAction.runRoutine, routineId: 'r1'));
      expect(keys.toSet().length, 4);
      expect(keys.every((k) => k.length <= 128), isTrue);

      // #33: lock() called while biometric auth is in flight discards stale auth result.
      final delayed = _DelayedBiometricAdapter();
      final vault = HugoBiometricVaultController(adapter: delayed);
      final pendingUnlock = vault.unlock(rpId: 'hugo.ai', challenge: 'chg-race');
      await Future<void>.delayed(Duration.zero);
      vault.lock();
      delayed.completer!.complete(
        const HugoVaultAuthResult(authenticated: true, method: HugoVaultUnlockMethod.biometric),
      );
      final res = await pendingUnlock;
      expect(res.authenticated, isFalse);
      expect(res.errorCode, 'lock_interrupted');
      expect(vault.isUnlocked, isFalse);
    });
  });
}

import 'package:material_ui/material_ui.dart';

import 'auth_loopback_controller.dart';

/// Web-login-first app authentication screen supporting browser loopback POST
/// handoff and one-time manual code fallback across all five UI states
/// (`idle`/empty, `loading`, `ready`/signedIn, `error`, `offline`).
class AuthLoopbackScreen extends StatefulWidget {
  const AuthLoopbackScreen({
    super.key,
    required this.controller,
  });

  final AuthLoopbackController controller;

  @override
  State<AuthLoopbackScreen> createState() => _AuthLoopbackScreenState();
}

class _AuthLoopbackScreenState extends State<AuthLoopbackScreen> {
  final TextEditingController _manualCodeController = TextEditingController();

  @override
  void dispose() {
    _manualCodeController.dispose();
    super.dispose();
  }

  String _statusLabel(AuthLoopbackPhase phase) {
    switch (phase) {
      case AuthLoopbackPhase.idle:
        return 'Sign in required';
      case AuthLoopbackPhase.starting:
        return 'Starting browser sign-in…';
      case AuthLoopbackPhase.waitingBrowser:
        return 'Waiting for browser sign-in…';
      case AuthLoopbackPhase.exchanging:
        return 'Finishing sign-in…';
      case AuthLoopbackPhase.signedIn:
        return 'Signed in to HuGo';
      case AuthLoopbackPhase.error:
        return 'Sign-in failed';
      case AuthLoopbackPhase.offline:
        return 'Offline — reconnect to sign in';
    }
  }

  @override
  Widget build(BuildContext context) {
    return ListenableBuilder(
      listenable: widget.controller,
      builder: (context, _) {
        final state = widget.controller.state;
        final isBusy = state.phase == AuthLoopbackPhase.starting ||
            state.phase == AuthLoopbackPhase.exchanging;
        final isOffline = state.phase == AuthLoopbackPhase.offline;
        final showManualInput =
            state.phase == AuthLoopbackPhase.waitingBrowser ||
                (state.phase == AuthLoopbackPhase.error &&
                    state.handoffId != null);

        return Scaffold(
          body: Center(
            child: ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 440),
              child: Padding(
                padding: const EdgeInsets.all(24),
                child: Column(
                  mainAxisSize: MainAxisSize.min,
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: [
                    Text(
                      'Sign in to HuGo',
                      style: Theme.of(context).textTheme.headlineSmall,
                    ),
                    const SizedBox(height: 8),
                    Text(
                      _statusLabel(state.phase),
                      key: const Key('auth_loopback_status'),
                    ),
                    if (state.errorMessage != null) ...[
                      const SizedBox(height: 8),
                      Text(
                        state.errorMessage!,
                        key: const Key('auth_loopback_error'),
                      ),
                    ],
                    const SizedBox(height: 16),
                    if (isBusy)
                      const Center(child: CircularProgressIndicator())
                    else if (state.phase != AuthLoopbackPhase.signedIn)
                      FilledButton(
                        key: const Key('auth_loopback_sign_in_button'),
                        onPressed: isOffline
                            ? null
                            : () => widget.controller.startSignIn(),
                        child: const Text('Sign in in browser'),
                      ),
                    if (showManualInput) ...[
                      const SizedBox(height: 16),
                      TextField(
                        key: const Key('auth_loopback_manual_code_input'),
                        controller: _manualCodeController,
                        decoration: const InputDecoration(
                          labelText: 'One-time verification code',
                          hintText: 'HUGO-XXXX-XXXX',
                        ),
                      ),
                      const SizedBox(height: 8),
                      OutlinedButton(
                        key: const Key('auth_loopback_manual_submit_button'),
                        onPressed: isOffline
                            ? null
                            : () => widget.controller.submitManualCode(
                                  _manualCodeController.text,
                                ),
                        child: const Text('Complete with manual code'),
                      ),
                    ],
                    if (state.phase == AuthLoopbackPhase.error) ...[
                      const SizedBox(height: 8),
                      TextButton(
                        key: const Key('auth_loopback_retry_button'),
                        onPressed: isOffline
                            ? null
                            : () => widget.controller.startSignIn(),
                        child: const Text('Try again'),
                      ),
                    ],
                  ],
                ),
              ),
            ),
          ),
        );
      },
    );
  }
}

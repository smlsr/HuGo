import 'package:material_ui/material_ui.dart';
import 'package:hugo_api/hugo_api.dart';

/// Shared media/file attachment forwarded from iOS Share Extension or Android
/// `ACTION_SEND` / `ACTION_SEND_MULTIPLE` intent.
@immutable
class HugoSharedAttachment {
  const HugoSharedAttachment({
    required this.name,
    required this.uri,
    required this.mimeType,
    required this.sizeBytes,
  });

  final String name;
  final String uri;
  final String mimeType;
  final int sizeBytes;

  bool get isImage => mimeType.toLowerCase().startsWith('image/');
}

/// Incoming OS share sheet payload (URL, text snippet, photo, or file).
@immutable
class HugoSharedPayload {
  const HugoSharedPayload({
    this.text,
    this.url,
    this.attachments = const <HugoSharedAttachment>[],
    this.sourceApp,
  });

  final String? text;
  final String? url;
  final List<HugoSharedAttachment> attachments;
  final String? sourceApp;

  bool get isEmpty =>
      (text == null || text!.trim().isEmpty) &&
      (url == null || url!.trim().isEmpty) &&
      attachments.isEmpty;

  /// Formats the user-visible message text combining optional text and URL.
  String buildMessageText() {
    final parts = <String>[
      if (text != null && text!.trim().isNotEmpty) text!.trim(),
      if (url != null && url!.trim().isNotEmpty) url!.trim(),
    ];
    if (parts.isEmpty && attachments.isNotEmpty) {
      return 'Shared ${attachments.length == 1 ? attachments.first.name : '${attachments.length} files'}';
    }
    return parts.join('\n');
  }
}

/// Outcome of submitting a share payload to a HUGO bot.
enum HugoShareOutcomeStatus {
  sent,
  signInRequired,
  emptyPayload,
  offline,
  failed,
}

@immutable
class HugoShareOutcome {
  const HugoShareOutcome({
    required this.status,
    this.botId,
    this.conversationId,
    this.message,
  });

  final HugoShareOutcomeStatus status;
  final String? botId;
  final String? conversationId;
  final String? message;
}

typedef SendSharedMessageFn = Future<String> Function({
  required String botId,
  required String text,
  required List<HugoSharedAttachment> attachments,
  required String idempotencyKey,
});

/// Handles OS share sheet payloads on iOS and Android.
///
/// Enforces active sign-in before sending (prompting sign-in when signed out)
/// and forwards URLs, text, photos, and files to the chosen bot (`atlas` by
/// default) with a deterministic `Idempotency-Key`.
class HugoShareSheetController {
  HugoShareSheetController({
    required this.isSignedIn,
    required this.sendSharedMessage,
    this.isOnline,
    this.maxAttachmentBytes = 50 * 1024 * 1024,
  });

  final bool Function() isSignedIn;
  final bool Function()? isOnline;
  final SendSharedMessageFn sendSharedMessage;
  final int maxAttachmentBytes;

  Future<HugoShareOutcome> submitShare({
    required HugoSharedPayload payload,
    required String botId,
    String? idempotencyKey,
  }) async {
    if (!isSignedIn()) {
      return const HugoShareOutcome(
        status: HugoShareOutcomeStatus.signInRequired,
        message: 'Sign in to HUGO to share with your bots.',
      );
    }
    if (isOnline != null && !isOnline!()) {
      return const HugoShareOutcome(
        status: HugoShareOutcomeStatus.offline,
        message: 'Offline — reconnect to send shared items.',
      );
    }
    if (payload.isEmpty) {
      return const HugoShareOutcome(
        status: HugoShareOutcomeStatus.emptyPayload,
        message: 'Nothing to share.',
      );
    }

    for (final att in payload.attachments) {
      if (att.sizeBytes < 0 || att.sizeBytes > maxAttachmentBytes) {
        return HugoShareOutcome(
          status: HugoShareOutcomeStatus.failed,
          message: '${att.name} exceeds attachment size limit.',
        );
      }
    }

    final text = payload.buildMessageText();
    final key = idempotencyKey ??
        'share:$botId:${text.hashCode}:${payload.attachments.length}';
    try {
      final convId = await sendSharedMessage(
        botId: botId,
        text: text,
        attachments: payload.attachments,
        idempotencyKey: key,
      );
      return HugoShareOutcome(
        status: HugoShareOutcomeStatus.sent,
        botId: botId,
        conversationId: convId,
        message: 'Sent to bot',
      );
    } catch (err) {
      return HugoShareOutcome(
        status: HugoShareOutcomeStatus.failed,
        botId: botId,
        message: 'Could not send shared item.',
      );
    }
  }
}

/// Mobile Share Sheet picker screen displayed when sharing URLs, photos, or
/// files into HUGO from iOS or Android.
class HugoShareSheetView extends StatefulWidget {
  const HugoShareSheetView({
    super.key,
    required this.controller,
    required this.payload,
    required this.bots,
    required this.isSignedIn,
    this.isOffline = false,
    this.onRequestSignIn,
    this.onSent,
  });

  final HugoShareSheetController controller;
  final HugoSharedPayload payload;
  final List<Bot> bots;
  final bool isSignedIn;
  final bool isOffline;
  final VoidCallback? onRequestSignIn;
  final void Function(HugoShareOutcome outcome)? onSent;

  @override
  State<HugoShareSheetView> createState() => _HugoShareSheetViewState();
}

class _HugoShareSheetViewState extends State<HugoShareSheetView> {
  String? _selectedBotId;
  bool _submitting = false;
  String? _statusMessage;

  @override
  void initState() {
    super.initState();
    if (widget.bots.isNotEmpty) {
      _selectedBotId = widget.bots.first.id;
    }
  }

  Future<void> _send() async {
    final botId = _selectedBotId;
    if (botId == null || botId.isEmpty) return;
    setState(() {
      _submitting = true;
      _statusMessage = 'Sending...';
    });
    final outcome = await widget.controller.submitShare(
      payload: widget.payload,
      botId: botId,
    );
    if (!mounted) return;
    setState(() {
      _submitting = false;
      _statusMessage = outcome.message;
    });
    if (outcome.status == HugoShareOutcomeStatus.sent) {
      widget.onSent?.call(outcome);
    }
  }

  @override
  Widget build(BuildContext context) {
    if (!widget.isSignedIn) {
      return Scaffold(
        key: const Key('share-sheet-view'),
        appBar: AppBar(title: const Text('Share to HUGO')),
        body: Center(
          key: const Key('share-sheet-signin-prompt'),
          child: Padding(
            padding: const EdgeInsets.all(24),
            child: Column(
              mainAxisSize: MainAxisSize.min,
              children: <Widget>[
                const Text(
                  'Sign in required',
                  style: TextStyle(fontSize: 18, fontWeight: FontWeight.w600),
                ),
                const SizedBox(height: 8),
                const Text(
                  'Sign in to your HUGO account to send links, photos, and files to a bot.',
                  textAlign: TextAlign.center,
                ),
                const SizedBox(height: 16),
                FilledButton(
                  key: const Key('share-sheet-signin-btn'),
                  onPressed: widget.onRequestSignIn,
                  child: const Text('Sign in'),
                ),
              ],
            ),
          ),
        ),
      );
    }

    return Scaffold(
      key: const Key('share-sheet-view'),
      appBar: AppBar(title: const Text('Share to HUGO')),
      body: Padding(
        padding: const EdgeInsets.all(16),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: <Widget>[
            if (widget.isOffline)
              const Padding(
                padding: EdgeInsets.only(bottom: 12),
                child: Text(
                  'Offline — reconnect to send',
                  key: Key('share-sheet-offline-banner'),
                ),
              ),
            Text(
              widget.payload.buildMessageText(),
              key: const Key('share-sheet-preview'),
            ),
            if (widget.payload.attachments.isNotEmpty)
              Padding(
                padding: const EdgeInsets.only(top: 8),
                child: Text(
                  '${widget.payload.attachments.length} attachment(s) ready',
                  key: const Key('share-sheet-attachments-count'),
                ),
              ),
            const SizedBox(height: 16),
            if (widget.bots.isEmpty)
              const Text(
                'No bots available',
                key: Key('share-sheet-empty-bots'),
              )
            else
              DropdownButtonFormField<String>(
                key: const Key('share-sheet-bot-picker'),
                initialValue: _selectedBotId,
                decoration: const InputDecoration(labelText: 'Destination bot'),
                items: widget.bots
                    .where((b) => b.id != null)
                    .map(
                      (b) => DropdownMenuItem<String>(
                        value: b.id,
                        child: Text(b.name ?? b.id!),
                      ),
                    )
                    .toList(growable: false),
                onChanged: _submitting
                    ? null
                    : (value) => setState(() => _selectedBotId = value),
              ),
            const SizedBox(height: 16),
            FilledButton(
              key: const Key('share-sheet-send-btn'),
              onPressed: (_submitting ||
                      widget.isOffline ||
                      widget.bots.isEmpty ||
                      widget.payload.isEmpty)
                  ? null
                  : _send,
              child: Text(_submitting ? 'Sending...' : 'Send to bot'),
            ),
            if (_statusMessage != null) ...<Widget>[
              const SizedBox(height: 12),
              Text(
                _statusMessage!,
                key: const Key('share-sheet-status-label'),
              ),
            ],
          ],
        ),
      ),
    );
  }
}

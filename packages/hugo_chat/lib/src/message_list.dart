import 'package:flutter/foundation.dart' show ValueListenable;
import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

/// Author role for a chat transcript message.
enum HugoMessageRole { user, assistant, system }

/// One tool or agent step shown as a collapsible activity row inside a message.
@immutable
class HugoActivityEntry {
  const HugoActivityEntry({
    required this.id,
    required this.title,
    required this.statusKind,
    required this.statusLabel,
    this.detail,
    this.durationLabel,
    this.initiallyExpanded = false,
  });

  final String id;
  final String title;
  final HugoStatusKind statusKind;
  final String statusLabel;
  final String? detail;
  final String? durationLabel;
  final bool initiallyExpanded;
}

/// One message item rendered by [HugoMessageList].
@immutable
class HugoChatMessage {
  const HugoChatMessage({
    required this.id,
    required this.role,
    required this.senderName,
    required this.text,
    this.timestampLabel,
    this.isStreaming = false,
    this.activities = const <HugoActivityEntry>[],
    this.inlineCard,
  });

  final String id;
  final HugoMessageRole role;
  final String senderName;
  final String text;
  final String? timestampLabel;
  final bool isStreaming;
  final List<HugoActivityEntry> activities;
  final Widget? inlineCard;
}

/// Collapsible tool-activity row carrying `Key('activity-row')` (SCREENS.md S03).
class HugoActivityRow extends StatefulWidget {
  const HugoActivityRow({
    super.key,
    required this.entry,
    this.rowKey = const Key('activity-row'),
    this.onToggle,
  });

  final HugoActivityEntry entry;
  final Key rowKey;
  final ValueChanged<bool>? onToggle;

  @override
  State<HugoActivityRow> createState() => _HugoActivityRowState();
}

class _HugoActivityRowState extends State<HugoActivityRow> {
  late bool _expanded;
  late bool _hasBeenExpanded;

  @override
  void initState() {
    super.initState();
    _expanded = widget.entry.initiallyExpanded;
    _hasBeenExpanded = _expanded;
  }

  void _toggle() {
    setState(() {
      _expanded = !_expanded;
      if (_expanded) {
        _hasBeenExpanded = true;
      }
    });
    widget.onToggle?.call(_expanded);
  }

  @override
  Widget build(BuildContext context) {
    final hugo = context.hugoTheme;
    final tokens = hugo.tokens;
    final duration = HugoMotion.resolveDuration(
      context,
      tokens.motionFast,
      tokens: tokens,
    );
    final hasDetail =
        widget.entry.detail != null && widget.entry.detail!.isNotEmpty;

    return DecoratedBox(
      decoration: BoxDecoration(
        color: tokens.fillSubtle,
        borderRadius: BorderRadius.circular(tokens.radiusMd),
        border: Border.all(
          color: hugo.isHighContrast
              ? tokens.fillBorderStrong
              : tokens.fillBorder,
          width: hugo.isHighContrast ? 1.5 : 1.0,
        ),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        mainAxisSize: MainAxisSize.min,
        children: <Widget>[
          Semantics(
            button: true,
            expanded: _expanded,
            label: '${widget.entry.title}, ${widget.entry.statusLabel}',
            child: InkWell(
              key: widget.rowKey,
              onTap: _toggle,
              borderRadius: BorderRadius.circular(tokens.radiusMd),
              child: Padding(
                padding: EdgeInsets.symmetric(
                  horizontal: tokens.controlPaddingXSm + 2,
                  vertical: 7,
                ),
                child: Row(
                  children: <Widget>[
                    Icon(
                      _expanded ? Icons.expand_more : Icons.chevron_right,
                      size: tokens.controlIconSm,
                      color: tokens.inkSecondary,
                    ),
                    const SizedBox(width: 6),
                    Expanded(
                      child: Text(
                        widget.entry.title,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(
                          fontSize: tokens.typeCaptionSize,
                          height:
                              tokens.typeCaptionLineHeight /
                              tokens.typeCaptionSize,
                          fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                          color: tokens.inkPrimary,
                        ),
                      ),
                    ),
                    if (widget.entry.durationLabel != null) ...<Widget>[
                      const SizedBox(width: 8),
                      Text(
                        widget.entry.durationLabel!,
                        style: TextStyle(
                          fontSize: tokens.typeCaptionSize,
                          color: tokens.inkMuted,
                        ),
                      ),
                    ],
                    const SizedBox(width: 8),
                    HugoStatusPill(
                      kind: widget.entry.statusKind,
                      label: widget.entry.statusLabel,
                    ),
                  ],
                ),
              ),
            ),
          ),
          if (hasDetail && !_expanded && !_hasBeenExpanded)
            const SizedBox.shrink()
          else if (hasDetail && duration == Duration.zero)
            if (_expanded)
              Container(
                key: Key('activity-detail-${widget.entry.id}'),
                width: double.infinity,
                padding: EdgeInsets.fromLTRB(
                  tokens.controlPaddingXMd,
                  0,
                  tokens.controlPaddingXMd,
                  10,
                ),
                child: DecoratedBox(
                  decoration: BoxDecoration(
                    color: tokens.surfaceCanvas,
                    borderRadius: BorderRadius.circular(tokens.radiusSm),
                    border: Border.all(color: tokens.fillBorder),
                  ),
                  child: Padding(
                    padding: const EdgeInsets.all(8),
                    child: Text(
                      widget.entry.detail!,
                      style: TextStyle(
                        fontFamily:
                            tokens.typeFontMono.split(',').first.trim(),
                        fontSize: tokens.typeMonoSize,
                        height:
                            tokens.typeMonoLineHeight / tokens.typeMonoSize,
                        color: tokens.inkCode,
                      ),
                    ),
                  ),
                ),
              )
            else
              const SizedBox.shrink()
          else if (hasDetail)
            AnimatedCrossFade(
              firstChild: const SizedBox.shrink(),
              secondChild: Container(
                key: Key('activity-detail-${widget.entry.id}'),
                width: double.infinity,
                padding: EdgeInsets.fromLTRB(
                  tokens.controlPaddingXMd,
                  0,
                  tokens.controlPaddingXMd,
                  10,
                ),
                child: DecoratedBox(
                  decoration: BoxDecoration(
                    color: tokens.surfaceCanvas,
                    borderRadius: BorderRadius.circular(tokens.radiusSm),
                    border: Border.all(color: tokens.fillBorder),
                  ),
                  child: Padding(
                    padding: const EdgeInsets.all(8),
                    child: Text(
                      widget.entry.detail!,
                      style: TextStyle(
                        fontFamily:
                            tokens.typeFontMono.split(',').first.trim(),
                        fontSize: tokens.typeMonoSize,
                        height:
                            tokens.typeMonoLineHeight / tokens.typeMonoSize,
                        color: tokens.inkCode,
                      ),
                    ),
                  ),
                ),
              ),
              crossFadeState: _expanded
                  ? CrossFadeState.showSecond
                  : CrossFadeState.showFirst,
              duration: duration,
            ),
        ],
      ),
    );
  }
}

/// Single chat transcript item with streaming text, collapsible activity rows,
/// and optional inline card.
class HugoMessageBubble extends StatelessWidget {
  const HugoMessageBubble({
    super.key,
    required this.message,
    this.streamingTextOverride,
    this.theme,
  });

  final HugoChatMessage message;
  final String? streamingTextOverride;
  final HugoThemeExtension? theme;

  @override
  Widget build(BuildContext context) {
    final hugo = theme ?? context.hugoTheme;
    final tokens = hugo.tokens;
    final isUser = message.role == HugoMessageRole.user;
    final isSystem = message.role == HugoMessageRole.system;
    final displayText = streamingTextOverride ?? message.text;

    final Color bgColor;
    final Color borderColor;
    if (isUser) {
      bgColor = tokens.fillControl;
      borderColor = hugo.isHighContrast ? hugo.accentColor : tokens.fillBorderStrong;
    } else if (isSystem) {
      bgColor = tokens.fillSubtle;
      borderColor = tokens.fillBorder;
    } else {
      bgColor = tokens.surfaceCard;
      borderColor = hugo.isHighContrast
          ? tokens.fillBorderStrong
          : tokens.fillBorder;
    }

    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 4),
      child: Align(
        alignment: isUser ? Alignment.centerRight : Alignment.centerLeft,
        child: ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 720),
          child: DecoratedBox(
            decoration: BoxDecoration(
              color: bgColor,
              borderRadius: BorderRadius.circular(tokens.radiusLg),
              border: Border.all(
                color: borderColor,
                width: hugo.isHighContrast ? 1.5 : 1.0,
              ),
            ),
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 10),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                mainAxisSize: MainAxisSize.min,
                children: <Widget>[
                  Row(
                    mainAxisSize: MainAxisSize.min,
                    children: <Widget>[
                      if (!isUser && !isSystem) ...<Widget>[
                        Container(
                          width: 8,
                          height: 8,
                          decoration: BoxDecoration(
                            color: hugo.accentColor,
                            shape: BoxShape.circle,
                          ),
                        ),
                        const SizedBox(width: 6),
                      ],
                      Text(
                        message.senderName,
                        style: TextStyle(
                          fontSize: tokens.typeCaptionSize,
                          height:
                              tokens.typeCaptionLineHeight /
                              tokens.typeCaptionSize,
                          fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                          color: isUser ? tokens.inkPrimary : tokens.inkSecondary,
                        ),
                      ),
                      if (message.timestampLabel != null) ...<Widget>[
                        const SizedBox(width: 8),
                        Text(
                          message.timestampLabel!,
                          style: TextStyle(
                            fontSize: tokens.typeCaptionSize,
                            color: tokens.inkMuted,
                          ),
                        ),
                      ],
                      if (message.isStreaming) ...<Widget>[
                        const SizedBox(width: 8),
                        HugoStatusPill(
                          key: const Key('message-streaming-pill'),
                          kind: HugoStatusKind.info,
                          label: 'Streaming',
                        ),
                      ],
                    ],
                  ),
                  if (displayText.isNotEmpty) ...<Widget>[
                    const SizedBox(height: 6),
                    Text(
                      message.isStreaming ? '$displayText▍' : displayText,
                      style: TextStyle(
                        fontSize: tokens.typeBodySize,
                        height: tokens.typeBodyLineHeight / tokens.typeBodySize,
                        fontWeight: hugoFontWeight(tokens.typeBodyWeight),
                        color: tokens.inkPrimary,
                      ),
                    ),
                  ],
                  if (message.activities.isNotEmpty) ...<Widget>[
                    const SizedBox(height: 8),
                    for (var i = 0; i < message.activities.length; i++) ...<Widget>[
                      if (i > 0) const SizedBox(height: 6),
                      HugoActivityRow(
                        entry: message.activities[i],
                        rowKey: message.activities.length == 1
                            ? const Key('activity-row')
                            : Key('activity-row-${message.activities[i].id}'),
                      ),
                    ],
                  ],
                  if (message.inlineCard != null) ...<Widget>[
                    const SizedBox(height: 10),
                    message.inlineCard!,
                  ],
                ],
              ),
            ),
          ),
        ),
      ),
    );
  }
}

/// Virtualized chat transcript backed by [ListView.builder] designed to hold
/// 60fps across 5,000+ messages while isolating streaming token updates.
class HugoMessageList extends StatelessWidget {
  const HugoMessageList({
    super.key,
    required this.messages,
    this.controller,
    this.reverse = false,
    this.padding = const EdgeInsets.symmetric(horizontal: 16, vertical: 12),
    this.emptyState,
    this.streamingMessageId,
    this.streamingTextListenable,
  });

  final List<HugoChatMessage> messages;
  final ScrollController? controller;
  final bool reverse;
  final EdgeInsetsGeometry padding;
  final Widget? emptyState;

  /// Optional message id bound to [streamingTextListenable] so incoming stream
  /// deltas rebuild only the single active bubble rather than the whole list.
  final String? streamingMessageId;
  final ValueListenable<String>? streamingTextListenable;

  @override
  Widget build(BuildContext context) {
    if (messages.isEmpty) {
      return Center(
        key: const Key('message-list-empty'),
        child: emptyState ??
            Text(
              'No messages yet',
              style: TextStyle(
                fontSize: context.hugoTokens.typeBodySize,
                color: context.hugoTokens.inkMuted,
              ),
            ),
      );
    }

    final hugo = context.hugoTheme;
    return ListView.builder(
      key: const Key('message-list'),
      controller: controller,
      reverse: reverse,
      padding: padding,
      addAutomaticKeepAlives: false,
      addRepaintBoundaries: false,
      addSemanticIndexes: false,
      itemCount: messages.length,
      itemBuilder: (BuildContext ctx, int index) {
        final msg = messages[index];
        if (streamingTextListenable != null &&
            streamingMessageId != null &&
            msg.id == streamingMessageId) {
          return RepaintBoundary(
            key: ValueKey<String>(msg.id),
            child: ValueListenableBuilder<String>(
              valueListenable: streamingTextListenable!,
              builder: (BuildContext bctx, String liveText, _) {
                return HugoMessageBubble(
                  message: msg,
                  streamingTextOverride: liveText,
                  theme: hugo,
                );
              },
            ),
          );
        }
        return RepaintBoundary(
          key: ValueKey<String>(msg.id),
          child: HugoMessageBubble(
            message: msg,
            theme: hugo,
          ),
        );
      },
    );
  }
}

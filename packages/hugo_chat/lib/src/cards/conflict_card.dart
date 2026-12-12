import 'dart:async';

import 'package:hugo_ui/hugo_ui.dart';
import 'package:material_ui/material_ui.dart';

import 'card_shell.dart';

/// Resolution strategies for offline sync `config_conflict` cards (DESIGN.md §7).
enum HugoConflictResolution {
  keepLocal,
  keepCloud,
  merge;

  String get displayLabel {
    switch (this) {
      case HugoConflictResolution.keepLocal:
        return 'Kept local version';
      case HugoConflictResolution.keepCloud:
        return 'Kept cloud version';
      case HugoConflictResolution.merge:
        return 'Merged changes';
    }
  }
}

/// Inline conflict resolution card surfaced when an offline edit conflicts with
/// a newer cloud revision (never silently applying last-writer-wins).
class HugoConflictCard extends StatefulWidget {
  const HugoConflictCard({
    super.key,
    required this.objectName,
    required this.localVersion,
    required this.cloudVersion,
    required this.localSummary,
    required this.cloudSummary,
    required this.onResolve,
    this.allowMerge = true,
    this.recordedResolution,
    this.canResolve = true,
  });

  final String objectName;
  final int localVersion;
  final int cloudVersion;
  final String localSummary;
  final String cloudSummary;
  final FutureOr<void> Function(HugoConflictResolution resolution) onResolve;
  final bool allowMerge;
  final HugoConflictResolution? recordedResolution;
  final bool canResolve;

  @override
  State<HugoConflictCard> createState() => _HugoConflictCardState();
}

class _HugoConflictCardState extends State<HugoConflictCard> {
  HugoConflictResolution? _localResolution;
  bool _submitting = false;
  String? _errorMessage;

  HugoConflictResolution? get _effectiveResolution =>
      widget.recordedResolution ?? _localResolution;

  Future<void> _resolve(HugoConflictResolution resolution) async {
    if (_submitting || _effectiveResolution != null || !widget.canResolve) {
      return;
    }
    setState(() {
      _submitting = true;
      _errorMessage = null;
    });
    try {
      await widget.onResolve(resolution);
      if (!mounted) return;
      setState(() {
        _submitting = false;
        _localResolution = resolution;
      });
    } catch (err) {
      if (!mounted) return;
      setState(() {
        _submitting = false;
        _errorMessage = err.toString();
      });
    }
  }

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    final resolved = _effectiveResolution;
    final enabled = resolved == null && !_submitting && widget.canResolve;

    return HugoChatCardShell(
      key: const Key('conflict-card'),
      title: 'Sync conflict on ${widget.objectName}',
      subtitle:
          'Local edit (v${widget.localVersion}) conflicts with cloud revision (v${widget.cloudVersion}).',
      statusKind: resolved != null ? HugoStatusKind.ok : HugoStatusKind.warn,
      statusLabel: resolved?.displayLabel ?? 'Conflict',
      errorMessage: _errorMessage,
      body: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        mainAxisSize: MainAxisSize.min,
        children: <Widget>[
          _VersionDiffBox(
            heading: 'Local (v${widget.localVersion})',
            summary: widget.localSummary,
          ),
          const SizedBox(height: 6),
          _VersionDiffBox(
            heading: 'Cloud (v${widget.cloudVersion})',
            summary: widget.cloudSummary,
          ),
          if (resolved != null) ...<Widget>[
            const SizedBox(height: 8),
            Text(
              resolved.displayLabel,
              key: const Key('conflict-recorded-resolution'),
              style: TextStyle(
                fontSize: tokens.typeCaptionSize,
                fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                color: tokens.statusOk,
              ),
            ),
          ],
        ],
      ),
      actions: <Widget>[
        HugoButton(
          key: const Key('conflict-keep-local'),
          label: 'Keep local',
          size: HugoButtonSize.sm,
          variant: HugoButtonVariant.primary,
          onPressed: enabled
              ? () => _resolve(HugoConflictResolution.keepLocal)
              : null,
        ),
        HugoButton(
          key: const Key('conflict-keep-cloud'),
          label: 'Keep cloud',
          size: HugoButtonSize.sm,
          variant: HugoButtonVariant.secondary,
          onPressed: enabled
              ? () => _resolve(HugoConflictResolution.keepCloud)
              : null,
        ),
        if (widget.allowMerge)
          HugoButton(
            key: const Key('conflict-merge'),
            label: 'Merge',
            size: HugoButtonSize.sm,
            variant: HugoButtonVariant.ghost,
            onPressed: enabled
                ? () => _resolve(HugoConflictResolution.merge)
                : null,
          ),
      ],
    );
  }
}

class _VersionDiffBox extends StatelessWidget {
  const _VersionDiffBox({required this.heading, required this.summary});

  final String heading;
  final String summary;

  @override
  Widget build(BuildContext context) {
    final tokens = context.hugoTokens;
    return DecoratedBox(
      decoration: BoxDecoration(
        color: tokens.fillSubtle,
        borderRadius: BorderRadius.circular(tokens.radiusSm),
        border: Border.all(color: tokens.fillBorder),
      ),
      child: Padding(
        padding: const EdgeInsets.all(8),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: <Widget>[
            Text(
              heading,
              style: TextStyle(
                fontSize: tokens.typeCaptionSize,
                fontWeight: hugoFontWeight(tokens.typeTitleWeight),
                color: tokens.inkSecondary,
              ),
            ),
            const SizedBox(height: 2),
            Text(
              summary,
              style: TextStyle(
                fontSize: tokens.typeCaptionSize,
                color: tokens.inkPrimary,
              ),
            ),
          ],
        ),
      ),
    );
  }
}

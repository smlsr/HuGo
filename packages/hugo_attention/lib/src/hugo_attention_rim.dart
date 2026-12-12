import 'dart:math' as math;

import 'package:flutter/widgets.dart';
import 'package:hugo_ui/hugo_ui.dart';

import 'attention_state.dart';
import 'attention_visuals.dart';

/// Shared Flutter glowing attention-state rim wrapping the official `hugo-mark`
/// (`CR-009`, `D-052`).
///
/// - Resolves rim and badge colours strictly from [HugoTokens] (`packages/hugo_ui`).
/// - Always pairs colour with an explicit accessible label (`Semantics` + visible
///   text label when [showLabel] is true) and numeric badge capped at `99+`.
/// - Stops all animations cleanly and renders a high-contrast static rim (double
///   crimson ring for [AttentionState.urgent]) when [MediaQuery.disableAnimations]
///   or OS reduce-motion is active.
class HugoAttentionRim extends StatefulWidget {
  const HugoAttentionRim({
    super.key,
    this.snapshot,
    this.signals,
    this.size = 40.0,
    this.themeMode,
    this.reducedMotion,
    this.showLabel = true,
    this.child,
    this.onActivate,
  });

  /// Precomputed snapshot from [computeAttentionState] (takes precedence over [signals]).
  final AttentionSnapshot? snapshot;

  /// Raw attention signals reduced internally when [snapshot] is omitted.
  final AttentionSignals? signals;

  /// Diameter of the rimmed icon in logical pixels.
  final double size;

  /// Optional theme mode override; otherwise inherits from [HugoTheme.of].
  final HugoThemeMode? themeMode;

  /// Optional reduced-motion override; otherwise reads [HugoMotion.prefersReducedMotion].
  final bool? reducedMotion;

  /// Whether to show the visible text label beside the icon (default `true`).
  final bool showLabel;

  /// Optional custom center widget; defaults to painting the official `hugo-mark`.
  final Widget? child;

  /// Invoked when activated (tap/Enter), receiving the snapshot and top target.
  final void Function(AttentionSnapshot snapshot, AttentionTarget? target)?
      onActivate;

  @override
  State<HugoAttentionRim> createState() => HugoAttentionRimState();
}

@visibleForTesting
class HugoAttentionRimState extends State<HugoAttentionRim>
    with SingleTickerProviderStateMixin {
  late final AnimationController _controller;

  /// Exposed for widget tests verifying animation stops under `disableAnimations`.
  bool get isAnimating => _controller.isAnimating;

  AttentionSnapshot get _resolvedSnapshot =>
      widget.snapshot ??
      computeAttentionState(widget.signals ?? const AttentionSignals());

  HugoTokenSet _resolveTokens(BuildContext context) {
    final overrideMode = widget.themeMode;
    if (overrideMode != null) {
      return HugoTokens.of(overrideMode);
    }
    return HugoTheme.of(context).tokens;
  }

  bool _resolveReducedMotion(BuildContext context) {
    return widget.reducedMotion ?? HugoMotion.prefersReducedMotion(context);
  }

  Duration _durationFor(AttentionAnimationStyle style) {
    switch (style) {
      case AttentionAnimationStyle.pulseFast:
        return const Duration(milliseconds: 900);
      case AttentionAnimationStyle.breathe:
        return const Duration(milliseconds: 2000);
      case AttentionAnimationStyle.sweep:
        return const Duration(milliseconds: 1400);
      case AttentionAnimationStyle.steady:
      case AttentionAnimationStyle.none:
        return Duration.zero;
    }
  }

  void _syncAnimation(BuildContext context) {
    final snapshot = _resolvedSnapshot;
    final reducedMotion = _resolveReducedMotion(context);
    final visuals = AttentionVisualSpec.resolve(
      snapshot.state,
      tokens: _resolveTokens(context),
    );
    final duration = _durationFor(visuals.animationStyle);

    if (reducedMotion || duration == Duration.zero) {
      if (_controller.isAnimating) {
        _controller.stop();
      }
      _controller.value = 0.0;
      return;
    }

    if (_controller.duration != duration) {
      _controller.duration = duration;
    }
    if (!_controller.isAnimating) {
      _controller.repeat();
    }
  }

  @override
  void initState() {
    super.initState();
    _controller = AnimationController(
      vsync: this,
      duration: const Duration(milliseconds: 1400),
    );
  }

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    _syncAnimation(context);
  }

  @override
  void didUpdateWidget(covariant HugoAttentionRim oldWidget) {
    super.didUpdateWidget(oldWidget);
    _syncAnimation(context);
  }

  @override
  void dispose() {
    _controller.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final snapshot = _resolvedSnapshot;
    final tokens = _resolveTokens(context);
    final reducedMotion = _resolveReducedMotion(context);
    final visuals = AttentionVisualSpec.resolve(snapshot.state, tokens: tokens);
    final badge = snapshot.badgeText ?? formatAttentionBadge(snapshot.badgeCount);
    final bgColor = tokens.surfaceCanvas;

    Widget paintedRim = AnimatedBuilder(
      animation: _controller,
      builder: (BuildContext context, Widget? child) {
        return CustomPaint(
          key: const Key('attention-rim-painter'),
          size: Size.square(widget.size),
          painter: HugoAttentionRimPainter(
            visuals: visuals,
            progress: reducedMotion ? 0.0 : _controller.value,
            reducedMotion: reducedMotion,
            backgroundColor: bgColor,
            paintDefaultMark: widget.child == null,
          ),
          child: child,
        );
      },
      child: widget.child != null
          ? Center(
              child: Opacity(
                opacity: visuals.desaturateMark ? 0.6 : 1.0,
                child: SizedBox.square(
                  dimension: widget.size * 0.66,
                  child: widget.child,
                ),
              ),
            )
          : null,
    );

    Widget iconStack = SizedBox.square(
      dimension: widget.size,
      child: Stack(
        clipBehavior: Clip.none,
        alignment: Alignment.center,
        children: <Widget>[
          paintedRim,
          if (badge != null)
            Positioned(
              right: -4,
              top: -4,
              child: ExcludeSemantics(
                child: DecoratedBox(
                  key: const Key('attention-badge'),
                  decoration: BoxDecoration(
                    color: visuals.rimColor,
                    borderRadius: BorderRadius.circular(tokens.radiusPill),
                    border: Border.all(color: bgColor, width: 1.5),
                  ),
                  child: Padding(
                    padding: const EdgeInsets.symmetric(
                      horizontal: 5.0,
                      vertical: 1.5,
                    ),
                    child: Text(
                      badge,
                      style: TextStyle(
                        color: visuals.badgeForegroundColor,
                        fontSize: 10.0,
                        fontWeight: FontWeight.w700,
                        height: 1.1,
                      ),
                    ),
                  ),
                ),
              ),
            ),
        ],
      ),
    );

    Widget content = Row(
      key: widget.onActivate == null ? const Key('attention-rim') : null,
      mainAxisSize: MainAxisSize.min,
      children: <Widget>[
        iconStack,
        if (widget.showLabel) ...<Widget>[
          const SizedBox(width: 8.0),
          ExcludeSemantics(
            child: Text(
              snapshot.accessibleLabel,
              key: const Key('attention-label'),
              style: TextStyle(
                color: visuals.rimColor,
                fontSize: tokens.typeCaptionSize,
                fontWeight: FontWeight.w600,
                height: tokens.typeCaptionLineHeight / tokens.typeCaptionSize,
              ),
            ),
          ),
        ],
      ],
    );

    if (widget.onActivate != null) {
      content = GestureDetector(
        key: const Key('attention-rim'),
        behavior: HitTestBehavior.opaque,
        onTap: () => widget.onActivate!(snapshot, snapshot.primaryTarget),
        child: content,
      );
    }

    return Semantics(
      label: snapshot.accessibleLabel,
      button: widget.onActivate != null,
      liveRegion: snapshot.state == AttentionState.urgent,
      child: content,
    );
  }
}

/// Custom painter rendering the token-mapped attention rim (normal glow/sweep
/// or high-contrast static ring under reduced motion) around the HuGo mark.
class HugoAttentionRimPainter extends CustomPainter {
  const HugoAttentionRimPainter({
    required this.visuals,
    required this.progress,
    required this.reducedMotion,
    required this.backgroundColor,
    required this.paintDefaultMark,
  });

  final AttentionVisualSpec visuals;
  final double progress;
  final bool reducedMotion;
  final Color backgroundColor;
  final bool paintDefaultMark;

  @override
  void paint(Canvas canvas, Size size) {
    final center = Offset(size.width / 2, size.height / 2);
    final radius = math.min(size.width, size.height) / 2;
    final strokeWidth = math.max(2.0, radius * 0.14);
    final ringRadius = radius - strokeWidth / 2;

    // Background disc for crisp contrast.
    canvas.drawCircle(
      center,
      ringRadius,
      Paint()..color = backgroundColor,
    );

    // Optional soft outer glow when motion is enabled.
    if (!reducedMotion && visuals.animationStyle != AttentionAnimationStyle.none) {
      final pulseFactor = switch (visuals.animationStyle) {
        AttentionAnimationStyle.pulseFast =>
          0.35 + 0.55 * (0.5 + 0.5 * math.sin(progress * 2 * math.pi)),
        AttentionAnimationStyle.breathe =>
          0.25 + 0.45 * (0.5 + 0.5 * math.sin(progress * 2 * math.pi)),
        AttentionAnimationStyle.sweep => 0.45,
        AttentionAnimationStyle.steady => 0.25,
        AttentionAnimationStyle.none => 0.0,
      };
      canvas.drawCircle(
        center,
        ringRadius,
        Paint()
          ..style = PaintingStyle.stroke
          ..strokeWidth = strokeWidth * 1.6
          ..color = visuals.rimColor.withValues(alpha: pulseFactor * 0.55)
          ..maskFilter = const MaskFilter.blur(BlurStyle.normal, 4.0),
      );
    }

    // Primary rim ring (gradient between rimColor and secondaryRimColor).
    final ringRect = Rect.fromCircle(center: center, radius: ringRadius);
    final ringPaint = Paint()
      ..style = PaintingStyle.stroke
      ..strokeWidth = strokeWidth
      ..shader = LinearGradient(
        begin: Alignment.topLeft,
        end: Alignment.bottomRight,
        colors: <Color>[visuals.rimColor, visuals.secondaryRimColor],
      ).createShader(ringRect);
    canvas.drawCircle(center, ringRadius, ringPaint);

    // High-contrast double crimson ring for urgent reduced-motion fallback.
    if (reducedMotion && visuals.doubleStaticRing) {
      canvas.drawCircle(
        center,
        ringRadius - strokeWidth * 1.25,
        Paint()
          ..style = PaintingStyle.stroke
          ..strokeWidth = math.max(1.5, strokeWidth * 0.65)
          ..color = visuals.rimColor,
      );
    }

    // Rotating sweep arc for working state when motion is enabled.
    if (!reducedMotion &&
        visuals.animationStyle == AttentionAnimationStyle.sweep) {
      final startAngle = progress * 2 * math.pi - math.pi / 2;
      canvas.drawArc(
        ringRect,
        startAngle,
        math.pi * 0.65,
        false,
        Paint()
          ..style = PaintingStyle.stroke
          ..strokeWidth = strokeWidth * 1.15
          ..strokeCap = StrokeCap.round
          ..color = visuals.secondaryRimColor,
      );
    }

    // Canonical HuGo figure mark centered inside the rim.
    if (paintDefaultMark) {
      _paintHugoMark(canvas, center, radius * 0.64);
    }
  }

  void _paintHugoMark(Canvas canvas, Offset center, double markRadius) {
    final scale = markRadius / 256.0;
    canvas.save();
    canvas.translate(center.dx - 256.0 * scale, center.dy - 256.0 * scale);
    canvas.scale(scale, scale);

    final headPaint = Paint()
      ..color = visuals.desaturateMark
          ? visuals.rimColor.withValues(alpha: 0.65)
          : const Color(0xFF00DFC4);
    if (!visuals.desaturateMark) {
      headPaint.shader = const LinearGradient(
        begin: Alignment.topLeft,
        end: Alignment.bottomRight,
        colors: <Color>[
          Color(0xFF00DFC4),
          Color(0xFF09B8C8),
          Color(0xFF2366EE),
        ],
      ).createShader(const Rect.fromLTWH(189.6, 61.7, 132.8, 132.8));
    }
    canvas.drawCircle(const Offset(256.0, 128.1), 66.4, headPaint);

    // Body silhouette matching `assets/brand/hugo-mark.svg` geometry.
    final bodyPath = Path()
      ..moveTo(88.8, 160.0)
      ..cubicTo(140.0, 210.0, 210.0, 233.0, 285.5, 225.6)
      ..cubicTo(335.0, 219.0, 380.0, 188.0, 416.2, 161.1)
      ..cubicTo(445.0, 155.0, 462.0, 195.0, 437.4, 225.8)
      ..cubicTo(395.0, 260.0, 375.0, 295.0, 372.4, 337.8)
      ..lineTo(373.0, 415.0)
      ..cubicTo(372.0, 445.0, 310.0, 455.0, 297.1, 421.4)
      ..lineTo(295.7, 345.0)
      ..cubicTo(290.0, 300.0, 222.0, 300.0, 215.9, 345.0)
      ..lineTo(215.9, 418.0)
      ..cubicTo(212.0, 455.0, 145.0, 455.0, 139.2, 419.6)
      ..lineTo(138.5, 340.0)
      ..cubicTo(135.0, 292.0, 115.0, 260.0, 79.6, 230.4)
      ..cubicTo(45.0, 200.0, 58.0, 160.0, 88.8, 160.0)
      ..close();

    final bodyPaint = Paint()
      ..color = visuals.desaturateMark
          ? visuals.rimColor.withValues(alpha: 0.55)
          : const Color(0xFF00DFCE);
    if (!visuals.desaturateMark) {
      bodyPaint.shader = const LinearGradient(
        begin: Alignment.topLeft,
        end: Alignment.bottomRight,
        colors: <Color>[
          Color(0xFF00DFCE),
          Color(0xFF04BA70),
          Color(0xFF178BC0),
          Color(0xFF2357F6),
        ],
      ).createShader(const Rect.fromLTWH(55.0, 155.0, 405.0, 300.0));
    }
    canvas.drawPath(bodyPath, bodyPaint);
    canvas.restore();
  }

  @override
  bool shouldRepaint(covariant HugoAttentionRimPainter oldDelegate) {
    return oldDelegate.visuals.state != visuals.state ||
        oldDelegate.visuals.rimColor != visuals.rimColor ||
        oldDelegate.visuals.secondaryRimColor != visuals.secondaryRimColor ||
        oldDelegate.progress != progress ||
        oldDelegate.reducedMotion != reducedMotion ||
        oldDelegate.backgroundColor != backgroundColor ||
        oldDelegate.paintDefaultMark != paintDefaultMark;
  }
}

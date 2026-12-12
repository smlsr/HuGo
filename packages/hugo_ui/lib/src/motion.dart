import 'package:flutter/physics.dart';
import 'package:flutter/widgets.dart';

import 'theme.dart';
import 'tokens.g.dart';

/// Spring-backed curve using Flutter's [SpringSimulation].
class HugoSpringCurve extends Curve {
  HugoSpringCurve(this.spring)
      : _simulation = SpringSimulation(spring, 0.0, 1.0, 0.0);

  final SpringDescription spring;
  final SpringSimulation _simulation;

  @override
  double transformInternal(double t) {
    return _simulation.x(t).clamp(0.0, 1.0);
  }
}

/// Motion primitives, spring presets, shared-element helpers, and OS
/// reduce-motion enforcement (DESIGN.md §18.6).
abstract final class HugoMotion {
  /// Snappy spring for micro-interactions (buttons, chips, toggles).
  static const SpringDescription snappy = SpringDescription(
    mass: 1.0,
    stiffness: 520.0,
    damping: 34.0,
  );

  /// Standard spring for cards, dialogs, sheets, and tab indicators.
  static const SpringDescription standard = SpringDescription(
    mass: 1.0,
    stiffness: 320.0,
    damping: 28.0,
  );

  /// Gentle spring for shared-element roster-to-chat route transitions.
  static const SpringDescription gentle = SpringDescription(
    mass: 1.0,
    stiffness: 210.0,
    damping: 24.0,
  );

  /// Returns true when the OS or enclosing [MediaQuery] requests reduced motion.
  static bool prefersReducedMotion(BuildContext? context) {
    if (context != null) {
      final mediaDisable = MediaQuery.maybeDisableAnimationsOf(context);
      if (mediaDisable != null) {
        return mediaDisable;
      }
    }
    return WidgetsBinding
        .instance
        .platformDispatcher
        .accessibilityFeatures
        .disableAnimations;
  }

  /// Resolves [normal] duration to [Duration.zero] when reduce-motion is active.
  static Duration resolveDuration(
    BuildContext context,
    Duration normal, {
    HugoTokenSet? tokens,
  }) {
    if (prefersReducedMotion(context)) {
      return tokens?.motionInstant ?? Duration.zero;
    }
    return normal;
  }

  /// Resolves [normal] curve to [Curves.linear] when reduce-motion is active.
  static Curve resolveCurve(BuildContext context, Curve normal) {
    if (prefersReducedMotion(context)) {
      return Curves.linear;
    }
    return normal;
  }

  /// Creates a [SpringSimulation] for the given [spring] preset, or returns
  /// null when reduce-motion is enabled (guaranteeing no spring simulation runs).
  static SpringSimulation? createSpringSimulation(
    BuildContext? context,
    SpringDescription spring, {
    double start = 0.0,
    double end = 1.0,
    double velocity = 0.0,
  }) {
    if (prefersReducedMotion(context)) {
      return null;
    }
    return SpringSimulation(spring, start, end, velocity);
  }

  /// Convenience factory for a shared-element page route with spring physics
  /// that collapses to an instant transition under OS reduce-motion.
  static HugoSharedElementPageRoute<T> sharedElementRoute<T>({
    required WidgetBuilder builder,
    SpringDescription spring = gentle,
    Duration? duration,
    RouteSettings? settings,
  }) {
    return HugoSharedElementPageRoute<T>(
      builder: builder,
      spring: spring,
      durationOverride: duration,
      settings: settings,
    );
  }
}

/// Shared-element wrapper that participates in [Hero] flights when motion is
/// enabled and renders statically without Hero flight under OS reduce-motion.
class HugoSharedElement extends StatelessWidget {
  const HugoSharedElement({
    super.key,
    required this.tag,
    required this.child,
  });

  final Object tag;
  final Widget child;

  @override
  Widget build(BuildContext context) {
    if (HugoMotion.prefersReducedMotion(context)) {
      return child;
    }
    return Hero(tag: tag, child: child);
  }
}

/// Route transition using spring physics and shared-element choreography when
/// animations are enabled, and switching instantaneously with zero spring
/// animations when OS reduce-motion (`disableAnimations`) is enabled.
class HugoSharedElementPageRoute<T> extends PageRoute<T> {
  HugoSharedElementPageRoute({
    required this.builder,
    this.spring = HugoMotion.gentle,
    this.durationOverride,
    this.barrierColorValue,
    super.settings,
  });

  final WidgetBuilder builder;
  final SpringDescription spring;
  final Duration? durationOverride;
  final Color? barrierColorValue;

  bool _lastTransitionUsedSpring = false;
  int _springRunCount = 0;

  /// Whether the most recent transition executed a spring animation.
  bool get lastTransitionUsedSpring => _lastTransitionUsedSpring;

  /// Total number of spring simulations initiated by this route.
  int get springRunCount => _springRunCount;

  bool _isReducedMotion([BuildContext? context]) {
    return HugoMotion.prefersReducedMotion(context ?? navigator?.context);
  }

  @override
  Color? get barrierColor => barrierColorValue;

  @override
  String? get barrierLabel => null;

  @override
  bool get maintainState => true;

  @override
  Duration get transitionDuration {
    if (_isReducedMotion()) {
      return Duration.zero;
    }
    if (durationOverride != null) {
      return durationOverride!;
    }
    final ctx = navigator?.context;
    final tokens = ctx != null ? HugoTheme.of(ctx).tokens : HugoTokens.dark;
    return tokens.motionSpringSettle;
  }

  @override
  Duration get reverseTransitionDuration {
    if (_isReducedMotion()) {
      return Duration.zero;
    }
    if (durationOverride != null) {
      return durationOverride!;
    }
    final ctx = navigator?.context;
    final tokens = ctx != null ? HugoTheme.of(ctx).tokens : HugoTokens.dark;
    return tokens.motionSlow;
  }

  @override
  Simulation? createSimulation({required bool forward}) {
    if (_isReducedMotion()) {
      _lastTransitionUsedSpring = false;
      return null;
    }
    _lastTransitionUsedSpring = true;
    _springRunCount += 1;
    return SpringSimulation(
      spring,
      forward ? 0.0 : 1.0,
      forward ? 1.0 : 0.0,
      0.0,
    );
  }

  @override
  Widget buildPage(
    BuildContext context,
    Animation<double> animation,
    Animation<double> secondaryAnimation,
  ) {
    return builder(context);
  }

  @override
  Widget buildTransitions(
    BuildContext context,
    Animation<double> animation,
    Animation<double> secondaryAnimation,
    Widget child,
  ) {
    if (_isReducedMotion(context)) {
      _lastTransitionUsedSpring = false;
      return child;
    }
    return AnimatedBuilder(
      animation: animation,
      child: child,
      builder: (BuildContext ctx, Widget? inner) {
        final value = animation.value;
        final opacity = value.clamp(0.0, 1.0);
        final dx = (1.0 - value) * 24.0;
        return Opacity(
          opacity: opacity,
          child: Transform.translate(offset: Offset(dx, 0.0), child: inner),
        );
      },
    );
  }
}

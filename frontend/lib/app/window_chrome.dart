import 'package:flutter/services.dart';
import 'package:flutter/widgets.dart';

import '../ui/theme.dart';
import 'links.dart';

/// Native window state pushed from `MainFlutterWindow.swift` over the
/// `k8sman/window` channel.
class WindowChrome {
  WindowChrome._();

  static const _channel = MethodChannel('k8sman/window');

  /// True while the window is in macOS fullscreen. The titlebar (with the
  /// traffic lights) is then hidden until the pointer reaches the top edge,
  /// so the app drops its 52pt titlebar band.
  static final isFullScreen = ValueNotifier<bool>(false);

  /// View ▸ Command Palette… in the native menu bar (set by the shell).
  static VoidCallback? onCommandPalette;

  /// The app menu's Settings… (⌘,), set by the shell.
  static VoidCallback? onSettings;

  /// Native menu items the shell answers: Go ▸ Back / Forward / Overview
  /// and Help ▸ Keyboard Shortcuts, by method name.
  static final Map<String, VoidCallback> menuActions = {};

  /// Listen for fullscreen changes. Call once at startup (macOS only).
  static void init() {
    if (!nativeMacChrome) return;
    _channel.setMethodCallHandler((call) async {
      switch (call.method) {
        case 'fullScreenChanged':
          isFullScreen.value = call.arguments == true;
        case 'commandPalette':
          onCommandPalette?.call();
        case 'settings':
          onSettings?.call();
        case 'openLink':
          if (call.arguments is String) LinkInbox.receive(call.arguments as String);
        case 'menu':
          menuActions[call.arguments]?.call();
      }
      return null;
    });
    // k8sman:// URLs the app delegate queued before Dart was listening
    // (including the one that launched the app).
    _channel.invokeListMethod<String>('linksReady').then((urls) => urls?.forEach(LinkInbox.receive), onError: (Object _) {});
    _channel.invokeMethod<bool>('isFullScreen').then((v) => isFullScreen.value = v == true, onError: (Object _) {});
  }
}

/// Rebuilds dependents when [WindowChrome.isFullScreen] changes. Installed
/// by `K8sManApp` around the whole app.
class WindowChromeScope extends InheritedNotifier<ValueNotifier<bool>> {
  WindowChromeScope({super.key, required super.child}) : super(notifier: WindowChrome.isFullScreen);

  static bool isFullScreen(BuildContext context) {
    final scope = context.dependOnInheritedWidgetOfExactType<WindowChromeScope>();
    return scope?.notifier?.value ?? WindowChrome.isFullScreen.value;
  }
}

/// Height of the top toolbar rows (nav header, table toolbar): the 52pt
/// unified titlebar band when windowed, a compact 40pt row in fullscreen.
double toolbarRowHeight(BuildContext context) => WindowChromeScope.isFullScreen(context) ? 40 : titlebarHeight;

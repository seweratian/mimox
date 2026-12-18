import Cocoa
import FlutterMacOS

@main
class AppDelegate: FlutterAppDelegate {
  private var window: MainFlutterWindow? { mainFlutterWindow as? MainFlutterWindow }

  override func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool {
    return true
  }

  override func applicationSupportsSecureRestorableState(_ app: NSApplication) -> Bool {
    return true
  }

  // The Dock icon, or opening the app again, while its window is in the tray.
  override func applicationShouldHandleReopen(
    _ sender: NSApplication, hasVisibleWindows flag: Bool
  ) -> Bool {
    window?.activate()
    return true
  }

  // mimox:// and clash:// links, also the one that launched the app, and
  // files dropped on the Dock icon.
  override func application(_ application: NSApplication, open urls: [URL]) {
    let files = urls.filter { $0.isFileURL }.map { $0.path }
    if !files.isEmpty { window?.deliver(paths: files) }
    for url in urls where !url.isFileURL { window?.deliver(link: url.absoluteString) }
  }
}

import Cocoa
import FlutterMacOS

class MainFlutterWindow: NSWindow {
  // `mimox/app`: links, dropped files and activations for Dart. What arrives
  // before Dart asked for it waits in the two pending fields.
  private var channel: FlutterMethodChannel?
  private var dartLinkReady = false
  private var dartImportReady = false
  private var pendingLink: String?
  private var pendingPaths: [String]?

  override func awakeFromNib() {
    let project = FlutterDartProject()
    project.dartEntrypointArguments = Array(CommandLine.arguments.dropFirst())
    let flutterViewController = FlutterViewController(project: project)
    self.contentViewController = flutterViewController
    self.setContentSize(NSSize(width: 1320, height: 860))
    self.center()

    RegisterGeneratedPlugins(registry: flutterViewController)

    let channel = FlutterMethodChannel(
      name: "mimox/app", binaryMessenger: flutterViewController.engine.binaryMessenger)
    channel.setMethodCallHandler { [weak self] call, result in
      self?.handle(call, result: result)
    }
    self.channel = channel
    registerForDraggedTypes([.fileURL])

    super.awakeFromNib()
  }

  private func handle(_ call: FlutterMethodCall, result: FlutterResult) {
    switch call.method {
    case "takeInitialLink":
      dartLinkReady = true
      result(pendingLink)
      pendingLink = nil
    case "takePendingImport":
      dartImportReady = true
      result(pendingPaths.map(payload))
      pendingPaths = nil
    default:
      result(FlutterMethodNotImplemented)
    }
  }

  // The same payload as the Windows runner's.
  private func payload(_ paths: [String]) -> [String: Any] {
    return ["kind": "paths", "paths": paths]
  }

  func activate() {
    NSApp.activate(ignoringOtherApps: true)
    makeKeyAndOrderFront(nil)
    channel?.invokeMethod("activate", arguments: nil)
  }

  func deliver(link: String) {
    if dartLinkReady {
      activate()
      channel?.invokeMethod("deepLink", arguments: link)
    } else {
      pendingLink = link
    }
  }

  func deliver(paths: [String]) {
    if dartImportReady {
      activate()
      channel?.invokeMethod("incomingImport", arguments: payload(paths))
    } else {
      pendingPaths = paths
    }
  }

  private func droppedFiles(_ sender: NSDraggingInfo) -> [String] {
    let urls = sender.draggingPasteboard.readObjects(
      forClasses: [NSURL.self], options: [.urlReadingFileURLsOnly: true])
    return (urls as? [URL] ?? []).prefix(256).map { $0.path }
  }

  @objc func draggingEntered(_ sender: NSDraggingInfo) -> NSDragOperation {
    return droppedFiles(sender).isEmpty ? [] : .copy
  }

  @objc func performDragOperation(_ sender: NSDraggingInfo) -> Bool {
    let files = droppedFiles(sender)
    if files.isEmpty { return false }
    deliver(paths: files)
    return true
  }
}

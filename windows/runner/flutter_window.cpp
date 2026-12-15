#include "flutter_window.h"

#include <flutter/standard_method_codec.h>

#include <optional>
#include <utility>
#include <vector>

#include "flutter/generated_plugin_registrant.h"

namespace {

constexpr UINT kWmCopyGlobalData = 0x0049;

std::string WideToUtf8(const std::wstring& wide) {
  if (wide.empty()) return {};
  const int needed = ::WideCharToMultiByte(
      CP_UTF8, 0, wide.data(), static_cast<int>(wide.size()), nullptr, 0,
      nullptr, nullptr);
  if (needed <= 0) return {};
  std::string out(static_cast<size_t>(needed), '\0');
  ::WideCharToMultiByte(CP_UTF8, 0, wide.data(), static_cast<int>(wide.size()),
                        out.data(), needed, nullptr, nullptr);
  return out;
}

flutter::EncodableValue MakeDroppedPathsPayload(
    const std::vector<std::string>& paths) {
  flutter::EncodableList list;
  list.reserve(paths.size());
  for (const auto& p : paths) {
    list.emplace_back(p);
  }
  flutter::EncodableMap map;
  map[flutter::EncodableValue("kind")] = flutter::EncodableValue("paths");
  map[flutter::EncodableValue("paths")] =
      flutter::EncodableValue(std::move(list));
  return flutter::EncodableValue(std::move(map));
}

}  // namespace

FlutterWindow::FlutterWindow(const flutter::DartProject& project)
    : project_(project) {}

FlutterWindow::~FlutterWindow() {}

bool FlutterWindow::OnCreate() {
  if (!Win32Window::OnCreate()) {
    return false;
  }

  RECT frame = GetClientArea();

  // The size here must match the window dimensions to avoid unnecessary surface
  // creation / destruction in the startup path.
  flutter_controller_ = std::make_unique<flutter::FlutterViewController>(
      frame.right - frame.left, frame.bottom - frame.top, project_);
  // Ensure that basic setup of the controller was successful.
  if (!flutter_controller_->engine() || !flutter_controller_->view()) {
    return false;
  }
  RegisterPlugins(flutter_controller_->engine());
  // Allow WM_COPYDATA and Explorer drag-and-drop messages from medium-IL
  // callers (e.g. browsers invoking clash:// or Explorer dragging config files)
  // even if MimoX was launched elevated (e.g. from the installer).
  ::ChangeWindowMessageFilterEx(GetHandle(), WM_COPYDATA, MSGFLT_ALLOW,
                                nullptr);
  ::ChangeWindowMessageFilterEx(GetHandle(), WM_DROPFILES, MSGFLT_ALLOW,
                                nullptr);
  ::ChangeWindowMessageFilterEx(GetHandle(), kWmCopyGlobalData, MSGFLT_ALLOW,
                                nullptr);
  ::DragAcceptFiles(GetHandle(), TRUE);

  app_channel_ =
      std::make_unique<flutter::MethodChannel<flutter::EncodableValue>>(
          flutter_controller_->engine()->messenger(), "mimox/app",
          &flutter::StandardMethodCodec::GetInstance());
  app_channel_->SetMethodCallHandler(
      [this](const flutter::MethodCall<flutter::EncodableValue>& call,
             std::unique_ptr<flutter::MethodResult<flutter::EncodableValue>>
                 result) {
        if (call.method_name() == "takeInitialLink") {
          dart_link_ready_ = true;
          if (!pending_link_.empty()) {
            std::string link = std::move(pending_link_);
            pending_link_.clear();
            result->Success(flutter::EncodableValue(link));
          } else {
            result->Success();
          }
          return;
        }
        if (call.method_name() == "takePendingImport") {
          dart_import_ready_ = true;
          if (!pending_drop_paths_.empty()) {
            auto payload = MakeDroppedPathsPayload(pending_drop_paths_);
            pending_drop_paths_.clear();
            result->Success(payload);
          } else {
            result->Success();
          }
          return;
        }
        result->NotImplemented();
      });

  SetChildContent(flutter_controller_->view()->GetNativeWindow());

  flutter_controller_->engine()->SetNextFrameCallback([&]() {
    this->Show();
  });

  // Flutter can complete the first frame before the "show window" callback is
  // registered. The following call ensures a frame is pending to ensure the
  // window is shown. It is a no-op if the first frame hasn't completed yet.
  flutter_controller_->ForceRedraw();

  return true;
}

void FlutterWindow::OnDestroy() {
  if (GetHandle() != nullptr) {
    ::DragAcceptFiles(GetHandle(), FALSE);
  }
  app_channel_ = nullptr;
  dart_link_ready_ = false;
  dart_import_ready_ = false;
  pending_drop_paths_.clear();
  if (flutter_controller_) {
    flutter_controller_ = nullptr;
  }

  Win32Window::OnDestroy();
}

void FlutterWindow::BringToFront(HWND hwnd) noexcept {
  if (::IsIconic(hwnd)) {
    ::ShowWindow(hwnd, SW_RESTORE);
  } else {
    ::ShowWindow(hwnd, SW_SHOW);
  }
  ::SetForegroundWindow(hwnd);
}

void FlutterWindow::HandleDropFiles(HWND hwnd, HDROP hdrop) noexcept {
  if (hdrop == nullptr) return;
  const UINT count = ::DragQueryFileW(hdrop, 0xFFFFFFFF, nullptr, 0);
  std::vector<std::string> paths;
  const UINT capped = count > 256 ? 256 : count;
  paths.reserve(capped);
  for (UINT i = 0; i < capped; ++i) {
    const UINT len = ::DragQueryFileW(hdrop, i, nullptr, 0);
    if (len == 0) continue;
    std::wstring wide(static_cast<size_t>(len), L'\0');
    if (::DragQueryFileW(hdrop, i, wide.data(), len + 1) > 0) {
      std::string utf8 = WideToUtf8(wide);
      if (!utf8.empty()) {
        paths.push_back(std::move(utf8));
      }
    }
  }
  ::DragFinish(hdrop);
  if (paths.empty()) return;

  BringToFront(hwnd);
  if (dart_import_ready_ && app_channel_) {
    app_channel_->InvokeMethod(
        "incomingImport",
        std::make_unique<flutter::EncodableValue>(
            MakeDroppedPathsPayload(paths)));
  } else {
    pending_drop_paths_ = std::move(paths);
  }
}

LRESULT
FlutterWindow::MessageHandler(HWND hwnd, UINT const message,
                              WPARAM const wparam,
                              LPARAM const lparam) noexcept {
  // Give Flutter, including plugins, an opportunity to handle window messages.
  if (flutter_controller_) {
    std::optional<LRESULT> result =
        flutter_controller_->HandleTopLevelWindowProc(hwnd, message, wparam,
                                                      lparam);
    if (result) {
      return *result;
    }
  }

  switch (message) {
    case WM_COPYDATA: {
      const auto* cds = reinterpret_cast<const COPYDATASTRUCT*>(lparam);
      if (cds == nullptr) {
        return FALSE;
      }
      if (cds->dwData == kCopyDataActivate) {
        BringToFront(hwnd);
        if (app_channel_) {
          app_channel_->InvokeMethod("activate", nullptr);
        }
        return TRUE;
      }
      if (cds->dwData == kCopyDataDeepLink) {
        BringToFront(hwnd);
        if (cds->lpData != nullptr && cds->cbData > 0 &&
            cds->cbData <= 65536) {
          std::string link(static_cast<const char*>(cds->lpData), cds->cbData);
          if (dart_link_ready_ && app_channel_) {
            app_channel_->InvokeMethod(
                "deepLink",
                std::make_unique<flutter::EncodableValue>(std::move(link)));
          } else {
            pending_link_ = std::move(link);
          }
        }
        return TRUE;
      }
      break;
    }
    case WM_DROPFILES: {
      HandleDropFiles(hwnd, reinterpret_cast<HDROP>(wparam));
      return 0;
    }
    case WM_FONTCHANGE:
      if (flutter_controller_ && flutter_controller_->engine()) {
        flutter_controller_->engine()->ReloadSystemFonts();
      }
      break;
  }

  return Win32Window::MessageHandler(hwnd, message, wparam, lparam);
}

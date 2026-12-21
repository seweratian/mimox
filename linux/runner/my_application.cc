#include "my_application.h"

#include <epoxy/gl.h>
#include <flutter_linux/flutter_linux.h>

#include <cstring>

#include "flutter/generated_plugin_registrant.h"

struct _MyApplication {
  GtkApplication parent_instance;
  char** dart_entrypoint_arguments;

  // The window, while it is open; hidden in the tray counts as open.
  GtkWindow* window;

  // `mimox/app`: links, dropped files and activations for Dart. What arrives
  // before Dart asked for it waits in the two fields below.
  FlMethodChannel* channel;
  gboolean dart_link_ready;
  gboolean dart_import_ready;
  char* pending_link;
  FlValue* pending_import;
};

G_DEFINE_TYPE(MyApplication, my_application, GTK_TYPE_APPLICATION)

static gboolean is_link(const char* text) {
  return g_ascii_strncasecmp(text, "mimox://", 8) == 0 ||
         g_ascii_strncasecmp(text, "clash://", 8) == 0;
}

static void invoke(MyApplication* self, const char* method, FlValue* args) {
  fl_method_channel_invoke_method(self->channel, method, args, nullptr, nullptr,
                                  nullptr);
}

static void deliver_link(MyApplication* self, const char* link) {
  if (!self->dart_link_ready) {
    g_free(self->pending_link);
    self->pending_link = g_strdup(link);
    return;
  }
  g_autoptr(FlValue) value = fl_value_new_string(link);
  invoke(self, "deepLink", value);
}

static void method_call_cb(FlMethodChannel* channel, FlMethodCall* call,
                           gpointer user_data) {
  MyApplication* self = MY_APPLICATION(user_data);
  const gchar* method = fl_method_call_get_name(call);
  g_autoptr(FlMethodResponse) response = nullptr;
  if (strcmp(method, "takeInitialLink") == 0) {
    self->dart_link_ready = TRUE;
    g_autoptr(FlValue) value = self->pending_link != nullptr
                                   ? fl_value_new_string(self->pending_link)
                                   : fl_value_new_null();
    g_clear_pointer(&self->pending_link, g_free);
    response = FL_METHOD_RESPONSE(fl_method_success_response_new(value));
  } else if (strcmp(method, "takePendingImport") == 0) {
    self->dart_import_ready = TRUE;
    g_autoptr(FlValue) value = self->pending_import != nullptr
                                   ? self->pending_import
                                   : fl_value_new_null();
    self->pending_import = nullptr;
    response = FL_METHOD_RESPONSE(fl_method_success_response_new(value));
  } else {
    response = FL_METHOD_RESPONSE(fl_method_not_implemented_response_new());
  }
  g_autoptr(GError) error = nullptr;
  if (!fl_method_call_respond(call, response, &error)) {
    g_warning("mimox/app: %s", error->message);
  }
}

// Files dropped on the window: the same payload as the Windows runner's.
static void drag_data_received_cb(GtkWidget* widget, GdkDragContext* context,
                                  gint x, gint y, GtkSelectionData* data,
                                  guint info, guint time, gpointer user_data) {
  MyApplication* self = MY_APPLICATION(user_data);
  g_auto(GStrv) uris = gtk_selection_data_get_uris(data);
  g_autoptr(FlValue) paths = fl_value_new_list();
  for (guint i = 0; uris != nullptr && uris[i] != nullptr && i < 256; i++) {
    g_autofree char* path = g_filename_from_uri(uris[i], nullptr, nullptr);
    if (path != nullptr && g_utf8_validate(path, -1, nullptr)) {
      fl_value_append_take(paths, fl_value_new_string(path));
    }
  }
  const gboolean any = fl_value_get_length(paths) > 0;
  gtk_drag_finish(context, any, FALSE, time);
  if (!any) return;

  g_autoptr(FlValue) payload = fl_value_new_map();
  fl_value_set_string_take(payload, "kind", fl_value_new_string("paths"));
  fl_value_set_string(payload, "paths", paths);
  if (self->dart_import_ready) {
    invoke(self, "incomingImport", payload);
  } else {
    g_clear_pointer(&self->pending_import, fl_value_unref);
    self->pending_import = fl_value_ref(payload);
  }
}

static void window_destroy_cb(GtkWidget* widget, gpointer user_data) {
  MyApplication* self = MY_APPLICATION(user_data);
  self->window = nullptr;
  g_clear_object(&self->channel);
}

// Called when first Flutter frame received.
static void first_frame_cb(MyApplication* self, FlView* view) {
  gtk_widget_show(gtk_widget_get_toplevel(GTK_WIDGET(view)));
}

// llvmpipe compiles several expensive Impeller shape variants synchronously
// on the raster thread. Use Skia's GL path there, keeping Flutter's default
// on hardware, unknown renderers and failed probes.
static bool uses_llvmpipe(GtkWindow* window) {
  if (g_strcmp0(g_getenv("MIMOX_LINUX_RENDERER"), "impeller") == 0 ||
      g_strcmp0(g_getenv("FLUTTER_LINUX_RENDERER"), "software") == 0) {
    return false;
  }
  GtkWidget* widget = GTK_WIDGET(window);
  gtk_widget_realize(widget);
  GdkWindow* surface = gtk_widget_get_window(widget);
  if (surface == nullptr) return false;

  g_autoptr(GdkGLContext) probe = gdk_window_create_gl_context(surface, nullptr);
  if (probe == nullptr || !gdk_gl_context_realize(probe, nullptr)) return false;

  g_autoptr(GdkGLContext) previous = nullptr;
  if (auto* current = gdk_gl_context_get_current()) {
    previous = GDK_GL_CONTEXT(g_object_ref(current));
  }
  gdk_gl_context_make_current(probe);
  const char* renderer = gdk_gl_context_get_current() == probe
                             ? reinterpret_cast<const char*>(glGetString(GL_RENDERER))
                             : nullptr;
  const bool software = renderer && g_str_has_prefix(renderer, "llvmpipe");
  if (previous != nullptr) {
    gdk_gl_context_make_current(previous);
  } else {
    gdk_gl_context_clear_current();
  }
  return software;
}

static void create_window(MyApplication* self) {
  GtkWindow* window =
      GTK_WINDOW(gtk_application_window_new(GTK_APPLICATION(self)));
  self->window = window;
  // MimoX draws its own title bar; without an RGBA visual the window has no
  // shadow on X11 (window_manager README).
  GdkScreen* screen = gtk_window_get_screen(window);
  GdkVisual* visual = gdk_screen_get_rgba_visual(screen);
  if (visual != nullptr && gdk_screen_is_composited(screen)) {
    gtk_widget_set_visual(GTK_WIDGET(window), visual);
  }
  gtk_window_set_default_size(window, 1320, 860);
  gtk_window_set_title(window, "MimoX");
  g_signal_connect(window, "destroy", G_CALLBACK(window_destroy_cb), self);

  g_autoptr(FlDartProject) project = fl_dart_project_new();
  if (uses_llvmpipe(window)) {
    g_debug("MimoX: llvmpipe detected, using Skia OpenGL");
    fl_dart_project_set_enable_impeller(project, FALSE);
  }
  fl_dart_project_set_dart_entrypoint_arguments(
      project, self->dart_entrypoint_arguments);

  FlView* view = fl_view_new(project);
  GdkRGBA background_color;
  gdk_rgba_parse(&background_color, "#000000");
  fl_view_set_background_color(view, &background_color);
  gtk_widget_show(GTK_WIDGET(view));
  gtk_container_add(GTK_CONTAINER(window), GTK_WIDGET(view));

  // Show the window when Flutter renders.
  // Requires the view to be realized so we can start rendering.
  g_signal_connect_swapped(view, "first-frame", G_CALLBACK(first_frame_cb),
                           self);
  gtk_widget_realize(GTK_WIDGET(view));

  fl_register_plugins(FL_PLUGIN_REGISTRY(view));

  g_autoptr(FlStandardMethodCodec) codec = fl_standard_method_codec_new();
  self->channel = fl_method_channel_new(
      fl_engine_get_binary_messenger(fl_view_get_engine(view)), "mimox/app",
      FL_METHOD_CODEC(codec));
  fl_method_channel_set_method_call_handler(self->channel, method_call_cb, self,
                                            nullptr);

  gtk_drag_dest_set(GTK_WIDGET(window), GTK_DEST_DEFAULT_ALL, nullptr, 0,
                    GDK_ACTION_COPY);
  gtk_drag_dest_add_uri_targets(GTK_WIDGET(window));
  g_signal_connect(window, "drag-data-received",
                   G_CALLBACK(drag_data_received_cb), self);

  gtk_widget_grab_focus(GTK_WIDGET(view));
}

// Implements GApplication::command_line. Runs in the first instance for its
// own start and for every later one: those only hand over their link and
// bring the window back.
static int my_application_command_line(GApplication* application,
                                       GApplicationCommandLine* command_line) {
  MyApplication* self = MY_APPLICATION(application);
  g_auto(GStrv) arguments =
      g_application_command_line_get_arguments(command_line, nullptr);
  if (self->window == nullptr) {
    // Dart reads a link among its own arguments.
    g_strfreev(self->dart_entrypoint_arguments);
    self->dart_entrypoint_arguments =
        g_strdupv(arguments[0] != nullptr ? arguments + 1 : arguments);
    create_window(self);
    return 0;
  }
  gtk_window_present(self->window);
  invoke(self, "activate", nullptr);
  for (char** argument = arguments; *argument != nullptr; argument++) {
    if (is_link(*argument)) deliver_link(self, *argument);
  }
  return 0;
}

// Implements GApplication::activate: a desktop that starts the app over D-Bus.
static void my_application_activate(GApplication* application) {
  MyApplication* self = MY_APPLICATION(application);
  if (self->window == nullptr) {
    create_window(self);
  } else {
    gtk_window_present(self->window);
    invoke(self, "activate", nullptr);
  }
}

// Implements GObject::dispose.
static void my_application_dispose(GObject* object) {
  MyApplication* self = MY_APPLICATION(object);
  g_clear_pointer(&self->dart_entrypoint_arguments, g_strfreev);
  g_clear_pointer(&self->pending_link, g_free);
  g_clear_pointer(&self->pending_import, fl_value_unref);
  g_clear_object(&self->channel);
  G_OBJECT_CLASS(my_application_parent_class)->dispose(object);
}

static void my_application_class_init(MyApplicationClass* klass) {
  G_APPLICATION_CLASS(klass)->activate = my_application_activate;
  G_APPLICATION_CLASS(klass)->command_line = my_application_command_line;
  G_OBJECT_CLASS(klass)->dispose = my_application_dispose;
}

static void my_application_init(MyApplication* self) {}

MyApplication* my_application_new() {
  // Set the program name to the application ID, which helps various systems
  // like GTK and desktop environments map this running application to its
  // corresponding .desktop file. This ensures better integration by allowing
  // the application to be recognized beyond its binary name.
  g_set_prgname(APPLICATION_ID);

  return MY_APPLICATION(g_object_new(
      my_application_get_type(), "application-id", APPLICATION_ID, "flags",
      G_APPLICATION_HANDLES_COMMAND_LINE, nullptr));
}

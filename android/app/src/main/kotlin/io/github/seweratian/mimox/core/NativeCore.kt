package io.github.seweratian.mimox.core

/**
 * JNI bridge to libmimox_core.so (Go, see core/android).
 *
 * Only ever touched from the `:core` process, so the Go runtime and mihomo are
 * never loaded into the UI process.
 * Every function that can fail returns the error text, or null on success.
 */
object NativeCore {
    init {
        System.loadLibrary("mimox_core")
    }

    /**
     * On success the core owns [tunFd] and closes it when it stops; after an
     * error it is still the caller's to close.
     */
    external fun nativeStart(
        homeDir: String,
        configPath: String,
        tunFd: Int,
        controllerUnix: String,
        secret: String,
    ): String?

    external fun nativeSetMode(mode: String): String?

    external fun nativeStop()

    /** Closes active connections after a network switch. */
    external fun nativeCloseConnections()

    /** Pushes underlying network DNS servers (comma-separated IPs) into mihomo's system DNS resolver. */
    external fun nativeUpdateSystemDns(servers: String)

    external fun nativeValidate(homeDir: String, configPath: String): String?

    /** Tools request file -> response file (core/tools/call.go). */
    external fun nativeCall(inPath: String, outPath: String): String?
}

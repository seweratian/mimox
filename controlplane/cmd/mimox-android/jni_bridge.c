//go:build android && cgo

// JNI glue for io.github.seweratian.mimox.host.ControlPlaneBridge. All JNI
// types stay on this side; Go sees only standard UTF-8 C strings.
//
// Ownership:
// - Java strings are copied into malloc'ed standard UTF-8 (via UTF-16, never
//   JNI Modified UTF-8) and freed here after the Go call returns.
// - Strings returned by the Go exports are malloc'ed; take_utf8 frees them.
// - The Kotlin host is one global reference from nativeStart until
//   nativeStop (or a failed start). Each upcall holds its own local reference,
//   so a concurrent stop never frees the object under a running call.
// - A Go thread that is not attached to the JVM is attached for one upcall and
//   detached afterwards; a JVM thread is left as it was.

#include <jni.h>
#include <pthread.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include "_cgo_export.h"

static JavaVM *g_vm;
static jobject g_host;
static jmethodID g_call;
static pthread_mutex_t g_lock = PTHREAD_MUTEX_INITIALIZER;

// Decodes standard UTF-8 into a Java string. Invalid bytes become U+FFFD.
static jstring utf8_to_jstring(JNIEnv *env, const char *s) {
    if (s == NULL) return NULL;
    const unsigned char *p = (const unsigned char *)s;
    size_t cap = strlen(s) + 1;
    jchar *u16 = (jchar *)malloc(cap * sizeof(jchar));
    if (u16 == NULL) return NULL;
    jsize len = 0;
    while (*p) {
        uint32_t cp;
        if (*p < 0x80) {
            cp = *p++;
        } else if ((*p & 0xE0) == 0xC0 && (p[1] & 0xC0) == 0x80) {
            cp = ((uint32_t)(*p & 0x1F) << 6) | (p[1] & 0x3F);
            p += 2;
        } else if ((*p & 0xF0) == 0xE0 && (p[1] & 0xC0) == 0x80 && (p[2] & 0xC0) == 0x80) {
            cp = ((uint32_t)(*p & 0x0F) << 12) | ((uint32_t)(p[1] & 0x3F) << 6) | (p[2] & 0x3F);
            p += 3;
        } else if ((*p & 0xF8) == 0xF0 && (p[1] & 0xC0) == 0x80 && (p[2] & 0xC0) == 0x80 && (p[3] & 0xC0) == 0x80) {
            cp = ((uint32_t)(*p & 0x07) << 18) | ((uint32_t)(p[1] & 0x3F) << 12) | ((uint32_t)(p[2] & 0x3F) << 6) | (p[3] & 0x3F);
            p += 4;
        } else {
            cp = 0xFFFD;
            p++;
        }
        if (cp <= 0xFFFF) {
            u16[len++] = (jchar)cp;
        } else if (cp <= 0x10FFFF) {
            cp -= 0x10000;
            u16[len++] = (jchar)(0xD800 + (cp >> 10));
            u16[len++] = (jchar)(0xDC00 + (cp & 0x3FF));
        } else {
            u16[len++] = 0xFFFD;
        }
    }
    jstring out = (*env)->NewString(env, u16, len);
    free(u16);
    return out;
}

// Converts a malloc'ed UTF-8 string from Go (or NULL) and frees it.
static jstring take_utf8(JNIEnv *env, char *s) {
    if (s == NULL) return NULL;
    jstring out = utf8_to_jstring(env, s);
    free(s);
    return out;
}

// Encodes a Java string as malloc'ed standard UTF-8; the caller frees it.
// Unpaired surrogates become U+FFFD. Returns NULL for NULL or on failure.
static char *jstring_to_utf8(JNIEnv *env, jstring s) {
    if (s == NULL) return NULL;
    jsize len = (*env)->GetStringLength(env, s);
    const jchar *u = (*env)->GetStringChars(env, s, NULL);
    if (u == NULL) return NULL;
    // Each UTF-16 unit needs at most 3 bytes; a pair needs 4 for 2 units.
    char *out = (char *)malloc((size_t)len * 3 + 1);
    if (out == NULL) {
        (*env)->ReleaseStringChars(env, s, u);
        return NULL;
    }
    size_t n = 0;
    for (jsize i = 0; i < len; i++) {
        uint32_t cp = u[i];
        if (cp >= 0xD800 && cp <= 0xDBFF && i + 1 < len && u[i + 1] >= 0xDC00 && u[i + 1] <= 0xDFFF) {
            cp = 0x10000 + ((cp - 0xD800) << 10) + (u[i + 1] - 0xDC00);
            i++;
        } else if (cp >= 0xD800 && cp <= 0xDFFF) {
            cp = 0xFFFD;
        }
        if (cp < 0x80) {
            out[n++] = (char)cp;
        } else if (cp < 0x800) {
            out[n++] = (char)(0xC0 | (cp >> 6));
            out[n++] = (char)(0x80 | (cp & 0x3F));
        } else if (cp < 0x10000) {
            out[n++] = (char)(0xE0 | (cp >> 12));
            out[n++] = (char)(0x80 | ((cp >> 6) & 0x3F));
            out[n++] = (char)(0x80 | (cp & 0x3F));
        } else {
            out[n++] = (char)(0xF0 | (cp >> 18));
            out[n++] = (char)(0x80 | ((cp >> 12) & 0x3F));
            out[n++] = (char)(0x80 | ((cp >> 6) & 0x3F));
            out[n++] = (char)(0x80 | (cp & 0x3F));
        }
    }
    out[n] = '\0';
    (*env)->ReleaseStringChars(env, s, u);
    return out;
}

static void clear_host(JNIEnv *env) {
    pthread_mutex_lock(&g_lock);
    jobject host = g_host;
    g_host = NULL;
    g_call = NULL;
    pthread_mutex_unlock(&g_lock);
    if (host != NULL) (*env)->DeleteGlobalRef(env, host);
}

// Called by Go. Returns the host's malloc'ed UTF-8 reply, or NULL when no
// host is registered, the thread cannot attach or the call threw.
static char *call_host(const char *op, const char *request) {
    JNIEnv *env = NULL;
    int attached = 0;
    char *reply = NULL;

    pthread_mutex_lock(&g_lock);
    JavaVM *vm = g_vm;
    if (vm == NULL || g_host == NULL) {
        pthread_mutex_unlock(&g_lock);
        return NULL;
    }
    jint got = (*vm)->GetEnv(vm, (void **)&env, JNI_VERSION_1_6);
    if (got == JNI_EDETACHED) {
        if ((*vm)->AttachCurrentThread(vm, &env, NULL) != JNI_OK) {
            pthread_mutex_unlock(&g_lock);
            return NULL;
        }
        attached = 1;
    } else if (got != JNI_OK) {
        pthread_mutex_unlock(&g_lock);
        return NULL;
    }
    jobject host = (*env)->NewLocalRef(env, g_host);
    jmethodID call = g_call;
    pthread_mutex_unlock(&g_lock);

    if (host != NULL) {
        jstring jop = utf8_to_jstring(env, op);
        jstring jreq = utf8_to_jstring(env, request);
        if (jop != NULL && jreq != NULL) {
            jstring res = (jstring)(*env)->CallObjectMethod(env, host, call, jop, jreq);
            if ((*env)->ExceptionCheck(env)) {
                (*env)->ExceptionClear(env);
            } else if (res != NULL) {
                reply = jstring_to_utf8(env, res);
            }
            if (res != NULL) (*env)->DeleteLocalRef(env, res);
        } else if ((*env)->ExceptionCheck(env)) {
            (*env)->ExceptionClear(env);
        }
        if (jop != NULL) (*env)->DeleteLocalRef(env, jop);
        if (jreq != NULL) (*env)->DeleteLocalRef(env, jreq);
        (*env)->DeleteLocalRef(env, host);
    }
    if (attached) (*vm)->DetachCurrentThread(vm);
    return reply;
}

// The host can enter another Go shared library (mihomo or Xray). Never
// run its cgo callbacks on a thread carrying the control plane's Go TLS.
struct host_call {
    const char *op;
    const char *request;
    char *reply;
};

static void *dispatch_host(void *arg) {
    struct host_call *call = arg;
    call->reply = call_host(call->op, call->request);
    return NULL;
}

char *mimox_host_call(const char *op, const char *request) {
    struct host_call call = {op, request, NULL};
    pthread_t thread;
    if (pthread_create(&thread, NULL, dispatch_host, &call) != 0) return NULL;
    pthread_join(thread, NULL);
    return call.reply;
}

// The other way round: a thread stays with the Go runtime it entered first,
// and on Android both keep their state in the same TLS slot. Kotlin's threads
// also enter mihomo, so they never enter the control plane themselves.
struct go_call {
    char *(*with)(char *, int64_t);
    char *(*plain)(void);
    char *text;
    int64_t epoch;
    char *error;
};

static void *enter_go(void *arg) {
    struct go_call *call = arg;
    call->error = call->with != NULL ? call->with(call->text, call->epoch) : call->plain();
    return NULL;
}

static char *run_go(struct go_call call) {
    pthread_t thread;
    if (pthread_create(&thread, NULL, enter_go, &call) != 0) return strdup("no thread for the control plane");
    pthread_join(thread, NULL);
    return call.error;
}

#define NATIVE(name) Java_io_github_seweratian_mimox_host_ControlPlaneBridge_##name

JNIEXPORT jstring JNICALL NATIVE(nativeStart)(JNIEnv *env, jobject thiz, jstring dataDir, jobject host, jlong epoch) {
    if (host == NULL) return utf8_to_jstring(env, "the host callback is required");
    jclass cls = (*env)->GetObjectClass(env, host);
    jmethodID call = (*env)->GetMethodID(env, cls, "hostCall", "(Ljava/lang/String;Ljava/lang/String;)Ljava/lang/String;");
    (*env)->DeleteLocalRef(env, cls);
    if (call == NULL) {
        (*env)->ExceptionClear(env);
        return utf8_to_jstring(env, "the host has no hostCall(String, String) method");
    }
    JavaVM *vm = NULL;
    if ((*env)->GetJavaVM(env, &vm) != JNI_OK) return utf8_to_jstring(env, "JavaVM unavailable");
    jobject global = (*env)->NewGlobalRef(env, host);
    if (global == NULL) return utf8_to_jstring(env, "out of memory for the host reference");

    pthread_mutex_lock(&g_lock);
    if (g_host != NULL) {
        pthread_mutex_unlock(&g_lock);
        (*env)->DeleteGlobalRef(env, global);
        return utf8_to_jstring(env, "the control plane is already running");
    }
    g_vm = vm;
    g_host = global;
    g_call = call;
    pthread_mutex_unlock(&g_lock);

    char *dir = jstring_to_utf8(env, dataDir);
    if (dir == NULL) {
        clear_host(env);
        return utf8_to_jstring(env, "invalid data directory");
    }
    char *err = run_go((struct go_call){.with = mimoxStart, .text = dir, .epoch = epoch});
    free(dir);
    if (err != NULL) clear_host(env);
    return take_utf8(env, err);
}

JNIEXPORT jstring JNICALL NATIVE(nativeStop)(JNIEnv *env, jobject thiz) {
    // Go releases the VPN through the host before the reference goes away.
    char *err = run_go((struct go_call){.plain = mimoxStop});
    clear_host(env);
    return take_utf8(env, err);
}

JNIEXPORT jstring JNICALL NATIVE(nativeNotifyVpnState)(JNIEnv *env, jobject thiz, jstring state, jlong epoch) {
    char *s = jstring_to_utf8(env, state);
    if (s == NULL) return utf8_to_jstring(env, "invalid VPN state");
    char *err = run_go((struct go_call){.with = mimoxNotifyVpnState, .text = s, .epoch = epoch});
    free(s);
    return take_utf8(env, err);
}

JNIEXPORT jstring JNICALL NATIVE(nativeRequestStop)(JNIEnv *env, jobject thiz) {
    return take_utf8(env, run_go((struct go_call){.plain = mimoxRequestStop}));
}

//go:build android && cgo

package main

/*
#include <stdint.h>
#include <stdlib.h>

// Implemented in jni_bridge.c: calls the Kotlin host synchronously and
// returns a malloc'ed UTF-8 reply that the caller frees, or NULL when the
// host is gone or the call failed in JNI.
char *mimox_v3_host_call(const char *op, const char *request);
*/
import "C"

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"unsafe"

	"github.com/seweratian/mimox/controlplane/adapter/androidhost"
	"github.com/seweratian/mimox/controlplane/adapter/shared"
	"github.com/seweratian/mimox/controlplane/api"
)

// version is set with -ldflags "-X main.version=..." by build_android.ps1.
var version = "dev"

func main() {}

// Every export returns NULL on success or a malloc'ed error that the C side
// frees. A Go panic is turned into that error and never crosses the C ABI.
func result(err error) *C.char {
	if err == nil {
		return nil
	}
	return C.CString(err.Error())
}

func guard(out **C.char) {
	if p := recover(); p != nil {
		*out = C.CString(fmt.Sprint("control plane panic: ", p))
	}
}

//export mimoxV3Start
func mimoxV3Start(dataDir *C.char, epoch C.int64_t) (out *C.char) {
	defer guard(&out)
	return result(startInstance(C.GoString(dataDir), jniHost{}, uint64(epoch)))
}

//export mimoxV3Stop
func mimoxV3Stop() (out *C.char) {
	defer guard(&out)
	return result(stopInstance())
}

//export mimoxV3NotifyVpnRevoked
func mimoxV3NotifyVpnRevoked(epoch C.int64_t) (out *C.char) {
	defer guard(&out)
	return result(notifyRevoked(uint64(epoch)))
}

//export mimoxV3NotifyVpnState
func mimoxV3NotifyVpnState(state *C.char, epoch C.int64_t) (out *C.char) {
	defer guard(&out)
	return result(notifyVpnState(C.GoString(state), uint64(epoch)))
}

//export mimoxV3RequestStop
func mimoxV3RequestStop() (out *C.char) {
	defer guard(&out)
	return result(requestStop())
}

//export mimoxV3Version
func mimoxV3Version() *C.char {
	return C.CString(version + " (protocol " + api.Version + ")")
}

// jniHost implements the host bridge by calling the Kotlin host. The JNI call
// is synchronous and cannot observe ctx; the Kotlin side bounds its own work.
type jniHost struct{}

type hostReply struct {
	Error *androidhost.HostError `json:"error,omitempty"`
	State *androidhost.HostState `json:"state,omitempty"`
}

func (jniHost) call(op string, request any) (hostReply, error) {
	payload, err := json.Marshal(request)
	if err != nil {
		return hostReply{}, err
	}
	cop, creq := C.CString(op), C.CString(string(payload))
	defer C.free(unsafe.Pointer(cop))
	defer C.free(unsafe.Pointer(creq))
	out := C.mimox_v3_host_call(cop, creq)
	if out == nil {
		return hostReply{}, errors.New("the Android host did not answer " + op)
	}
	defer C.free(unsafe.Pointer(out))
	var reply hostReply
	if err := json.Unmarshal([]byte(C.GoString(out)), &reply); err != nil {
		return hostReply{}, fmt.Errorf("invalid Android host reply to %s: %w", op, err)
	}
	if reply.Error != nil {
		return reply, reply.Error
	}
	return reply, nil
}

func (h jniHost) SetMode(_ context.Context, id, mode string) error {
	_, err := h.call("setMode", map[string]string{"deploymentId": id, "mode": mode})
	return err
}

func (h jniHost) Probe(input, output, xray string, socks shared.SOCKSEndpoint) error {
	_, err := h.call("probe", map[string]string{"input": input, "output": output, "xray": xray,
		"port": strconv.Itoa(socks.Port), "user": socks.User, "password": socks.Password})
	return err
}

func (h jniHost) Validate(_ context.Context, r androidhost.StartRequest) error {
	_, err := h.call("validate", r)
	return err
}

func (h jniHost) Start(_ context.Context, r androidhost.StartRequest) error {
	_, err := h.call("start", r)
	return err
}

func (h jniHost) Stop(context.Context) error {
	_, err := h.call("stop", struct{}{})
	return err
}

func (h jniHost) Observe(context.Context) (androidhost.HostState, error) {
	reply, err := h.call("observe", struct{}{})
	if err != nil {
		return androidhost.HostState{}, err
	}
	if reply.State == nil {
		return androidhost.HostState{}, errors.New("the Android host returned no state")
	}
	return *reply.State, nil
}

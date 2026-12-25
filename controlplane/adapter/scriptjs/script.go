// Package scriptjs runs override scripts in an isolated JavaScript runtime.
package scriptjs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/dop251/goja"
	"github.com/dop251/goja/parser"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
)

// scriptTimeout is a variable only so tests can lengthen it.
var scriptTimeout = time.Second

const (
	maxSourceBytes = 1 << 20
	maxConfigBytes = 16 << 20
	maxErrorBytes  = 4 << 10
	maxOutputBytes = 64 << 10 // of the console in one run
)

// Run calls main(config, profileName) with a detached JSON copy of config.
// The host provides nothing but a console, whose lines are in the outcome. A
// script rejection is reported there too, while cancellation follows the
// caller's context.
func Run(ctx context.Context, source string, config catalog.Config, profileName string) (out compiler.ScriptOutcome, err error) {
	if err := ctx.Err(); err != nil {
		return out, err
	}
	reject := func(message string) (compiler.ScriptOutcome, error) {
		message = truncateUTF8(message)
		out.Config, out.Error = nil, &message
		return out, nil
	}
	if len(source) > maxSourceBytes {
		return reject("script source is larger than 1 MB")
	}
	input, err := json.Marshal(config)
	if err != nil {
		return compiler.ScriptOutcome{}, fmt.Errorf("encode script config: %w", err)
	}
	if len(input) > maxConfigBytes {
		return reject("script input is larger than 16 MB")
	}

	if err := acquireScriptSlot(ctx); err != nil {
		return out, err
	}
	defer releaseScriptSlot()

	vm := goja.New()
	// The default parser can read local source maps, including from eval.
	vm.SetParserOptions(parser.WithDisableSourceMaps)
	vm.SetMaxCallStackSize(1024)
	// Capture trusted built-ins before a script can shadow them.
	parse, _ := goja.AssertFunction(vm.Get("JSON").ToObject(vm).Get("parse"))
	stringify, _ := goja.AssertFunction(vm.Get("JSON").ToObject(vm).Get("stringify"))
	isArray, _ := goja.AssertFunction(vm.Get("Array").ToObject(vm).Get("isArray"))
	if err := installMemoryGuards(vm); err != nil {
		return out, err
	}
	if err := installConsole(vm, stringify, &out.Output); err != nil {
		return out, err
	}
	// Parsed before any script runs, so the input is not charged to it.
	jsConfig, err := parse(goja.Undefined(), vm.ToValue(string(input)))
	if err != nil {
		return compiler.ScriptOutcome{}, fmt.Errorf("decode script config: %w", err)
	}

	runCtx, cancel := context.WithTimeout(ctx, scriptTimeout)
	defer cancel()
	stop := context.AfterFunc(runCtx, func() { vm.Interrupt(runCtx.Err()) })
	defer stop()
	var overBudget atomic.Bool
	defer func() {
		if recover() != nil {
			out, err = reject("script execution failed")
		}
		if ctx.Err() != nil {
			out.Config, out.Error, err = nil, nil, ctx.Err()
		} else if overBudget.Load() {
			out, err = reject(fmt.Sprintf("%v (%d MiB)", errScriptMemoryLimit, maxScriptAllocBytes>>20))
		} else if runCtx.Err() != nil {
			out, err = reject(fmt.Sprintf("script ran longer than %v", scriptTimeout))
		}
	}()
	// Deferred last, so the monitor has exited before the outcome is settled.
	stopWatch := watchAllocations(vm, &overBudget)
	defer stopWatch()

	if _, err := vm.RunScript("override.js", source); err != nil {
		return reject(scriptError(err))
	}
	main, ok := goja.AssertFunction(vm.Get("main"))
	if !ok {
		return reject("script must define function main(config, profileName)")
	}
	value, err := main(goja.Undefined(), jsConfig, vm.ToValue(profileName))
	if err != nil {
		return reject(scriptError(err))
	}
	if obj, ok := value.(*goja.Object); ok && obj.ExportType() == reflect.TypeFor[*goja.Promise]() {
		promise := obj.Export().(*goja.Promise)
		switch promise.State() {
		case goja.PromiseStateFulfilled:
			value = promise.Result()
		case goja.PromiseStateRejected:
			return reject("main rejected: " + jsText(promise.Result()))
		default:
			return reject("main returned a promise that never settled")
		}
	}
	const badResult = "main must return the config object"
	if _, ok := value.(*goja.Object); !ok {
		return reject(badResult)
	}
	if _, ok := goja.AssertFunction(value); ok {
		return reject(badResult)
	}
	array, err := isArray(goja.Undefined(), value)
	if err != nil {
		return reject(scriptError(err))
	}
	if array.ToBoolean() {
		return reject(badResult)
	}
	encoded, err := stringify(goja.Undefined(), value)
	stopWatch() // script code has finished; decoding below is the host's
	if err != nil {
		return reject(scriptError(err))
	}
	serialized, ok := encoded.(goja.String)
	if !ok {
		return reject(badResult)
	}
	if serialized.Length() > maxConfigBytes {
		return reject("script output is larger than 16 MB")
	}
	output := serialized.String()
	if len(output) > maxConfigBytes {
		return reject("script output is larger than 16 MB")
	}
	var result catalog.Config
	if err := compiler.DecodeJSON([]byte(output), &result); err != nil || result == nil {
		return reject(badResult)
	}
	out.Config = yamlScalars(result).(catalog.Config)
	return out, nil
}

// Keep JSON numbers numeric when stockengine marshals the compiled plan as YAML.
func yamlScalars(value any) any {
	switch value := value.(type) {
	case catalog.Config:
		for key, item := range value {
			value[key] = yamlScalars(item)
		}
	case []any:
		for index, item := range value {
			value[index] = yamlScalars(item)
		}
	case json.Number:
		if integer, err := value.Int64(); err == nil {
			return integer
		}
		if number, err := value.Float64(); err == nil {
			return number
		}
	}
	return value
}

// installConsole gives scripts a console that appends each call to lines, up
// to maxOutputBytes in all.
func installConsole(vm *goja.Runtime, stringify goja.Callable, lines *[]string) error {
	left := maxOutputBytes
	write := func(call goja.FunctionCall) goja.Value {
		if left <= 0 {
			return goja.Undefined()
		}
		words := make([]string, len(call.Arguments))
		for i, value := range call.Arguments {
			words[i] = consoleText(stringify, value)
		}
		line := truncateUTF8(strings.Join(words, " "))
		if left -= len(line) + 1; left <= 0 {
			line = "…"
		}
		*lines = append(*lines, line)
		return goja.Undefined()
	}
	console := vm.NewObject()
	for _, level := range []string{"log", "info", "debug", "warn", "error"} {
		if err := console.Set(level, write); err != nil {
			return fmt.Errorf("set script console method: %w", err)
		}
	}
	return vm.Set("console", console)
}

// consoleText is value as a console shows it: objects as JSON, anything
// else, errors and functions included, as text.
func consoleText(stringify goja.Callable, value goja.Value) string {
	if object, ok := value.(*goja.Object); !ok || object.ClassName() == "Error" {
		return jsText(value)
	}
	encoded, err := stringify(goja.Undefined(), value)
	if err != nil {
		if errors.As(err, new(*goja.Exception)) { // such as a circular object
			return scriptError(err)
		}
		panic(err) // the script was stopped: no code of it may run on
	}
	if goja.IsUndefined(encoded) { // a function
		return jsText(value)
	}
	return jsText(encoded)
}

// jsText is value as text, cut to maxErrorBytes.
func jsText(value goja.Value) string {
	s, ok := value.ToString().(goja.String)
	if !ok {
		// Symbols expose their description through String.
		return truncateUTF8(value.String())
	}
	if s.Length() > maxErrorBytes {
		s = s.Substring(0, maxErrorBytes)
	}
	return truncateUTF8(s.String())
}

func truncateUTF8(text string) string {
	if len(text) <= maxErrorBytes {
		return text
	}
	limit := maxErrorBytes
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit]
}

func scriptError(err error) string {
	var exception *goja.Exception
	if errors.As(err, &exception) {
		message := jsText(exception.Value())
		if stack := exception.Stack(); len(stack) > 0 {
			message += " at " + stack[0].Position().String()
		}
		return message
	}
	return err.Error()
}

// Package command runs fixed system tools for platform adapters with a
// timeout and bounded output. Adapters build every argument list themselves.
package command

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// Runner looks up and runs a tool; tests supply a fake.
type Runner interface {
	LookPath(name string) (string, error)
	Run(ctx context.Context, name string, args []string, stdin []byte) ([]byte, error)
}

const (
	commandTimeout = 15 * time.Second
	maxOutput      = 4 << 20
)

// Exec runs real executables.
type Exec struct {
	// ExtraEnv overrides inherited variables for this runner's children only.
	ExtraEnv []string
}

func (Exec) LookPath(name string) (string, error) { return exec.LookPath(name) }

func (e Exec) Run(ctx context.Context, name string, args []string, stdin []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	if len(e.ExtraEnv) != 0 {
		cmd.Env = append(cmd.Environ(), e.ExtraEnv...)
	}
	cmd.Stdin = bytes.NewReader(stdin)
	var stdout, stderr limitedBuffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if stdout.overflow {
		return nil, fmt.Errorf("%s output exceeds %d bytes", name, maxOutput)
	}
	if err != nil {
		detail := strings.TrimSpace(stderr.String())
		if len(detail) > 512 {
			detail = detail[:512]
		}
		return stdout.Bytes(), fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, detail)
	}
	return stdout.Bytes(), nil
}

type limitedBuffer struct {
	bytes.Buffer
	overflow bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > maxOutput {
		b.overflow = true
		return 0, errors.New("output limit exceeded")
	}
	return b.Buffer.Write(p)
}

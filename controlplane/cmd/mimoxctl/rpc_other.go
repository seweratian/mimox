//go:build !linux

package main

import "errors"

func assumeRPCUser(string) error {
	return errors.New("rpcd identity is only available on Linux")
}

//go:build !unix && !windows

package tools

import "os/exec"

func detach(*exec.Cmd) (started func() error, ended func()) {
	return func() error { return nil }, func() {}
}

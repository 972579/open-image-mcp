//go:build !windows

package stdio

import "syscall"

// detached returns process attributes that put the worker in a session of its
// own, so signals the client sends to its server's process group do not reach
// it.
func detached() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }

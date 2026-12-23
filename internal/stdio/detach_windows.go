//go:build windows

package stdio

import "syscall"

// detachedProcess is Windows' DETACHED_PROCESS creation flag: the process does
// not share the parent's console.
const detachedProcess = 0x00000008

// detached returns process attributes that separate the worker from the
// parent's console and process group, so closing or interrupting those does
// not end it.
func detached() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | detachedProcess, HideWindow: true}
}

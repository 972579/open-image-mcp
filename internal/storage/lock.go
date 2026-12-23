package storage

import (
	"errors"
	"os"
)

// lockHistory takes the lock that keeps other processes away from the history
// index (the app, the headless server and one stdio server per MCP client all
// use the same file), waiting until it is free. Without it, an image recorded
// by one process while another rewrites the file in Delete would be lost.
//
// The lock is held on a separate file, historyPath + ".lock", because Delete
// replaces the history file itself. The operating system releases it when the
// holder exits, even after a crash. The caller must also hold s.mu.
//
// It returns the function that releases the lock, or an error such as
// os.ErrNotExist when the history's directory does not exist. On file systems
// without lock support it succeeds without locking.
func (s *Store) lockHistory() (unlock func(), err error) {
	f, err := os.OpenFile(s.historyPath+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockFile(f); err != nil {
		f.Close()
		if errors.Is(err, errors.ErrUnsupported) {
			return func() {}, nil
		}
		return nil, err
	}
	return func() {
		_ = unlockFile(f)
		f.Close()
	}, nil
}

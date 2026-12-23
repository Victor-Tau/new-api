package service

import "sync"

var logExportLocks sync.Map

// AcquireLogExportLock reserves the one log export a user may run at a time.
func AcquireLogExportLock(userId int) (release func(), ok bool) {
	if _, running := logExportLocks.LoadOrStore(userId, struct{}{}); running {
		return nil, false
	}
	return func() { logExportLocks.Delete(userId) }, true
}

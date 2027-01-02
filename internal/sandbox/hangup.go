package sandbox

import (
	"context"
	"errors"
	"syscall"
)

// hungUp waits until the other side has closed the connection, or the context has ended. One that has only finished sending
// still waits for the answer. Nothing is read here.
func hungUp(ctx context.Context, connection int) error {
	poll, err := syscall.EpollCreate1(syscall.EPOLL_CLOEXEC)
	if err != nil {
		return err
	}
	defer syscall.Close(poll)
	if err := syscall.EpollCtl(poll, syscall.EPOLL_CTL_ADD, connection, &syscall.EpollEvent{Events: syscall.EPOLLHUP}); err != nil {
		return err
	}
	events := make([]syscall.EpollEvent, 1)
	for ctx.Err() == nil {
		const patience = 200 // milliseconds, after which the context is looked at
		found, err := syscall.EpollWait(poll, events, patience)
		if err != nil && !errors.Is(err, syscall.EINTR) {
			return err
		}
		if found > 0 {
			return nil
		}
	}
	return nil
}

//go:build !baremetal

package ipc

import "context"

type channelNotify struct {
	wakeCh chan struct{}
}

func (n *channelNotify) init() {
	if n.wakeCh == nil {
		n.wakeCh = make(chan struct{}, 1)
	}
}

func (n *channelNotify) signal() {
	if n.wakeCh == nil {
		return
	}
	select {
	case n.wakeCh <- struct{}{}:
	default:
	}
}

func (n *channelNotify) clearBeforeCheck() {}

func (n *channelNotify) wait(ctx context.Context) error {
	if ctx != nil && ctx.Done() != nil {
		select {
		case <-n.wakeCh:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	<-n.wakeCh
	return nil
}

//go:build darwin && cgo

// Copyright (c) 2026 Tarek Wasfy. All rights reserved.
package machost

import "fmt"

// NativeEndpointLifecycle ties one endpoint's Apple command lifetime to its
// worker. All methods run on the same controller queue as registry commands.
// The responder must only enqueue the Apple response and must never block.
// Pause waits asynchronously for network cancellation before acknowledging the
// native pause; Destroy removes the mapping only after worker Done closes.
type NativeEndpointLifecycle struct {
	worker                        *NativeEndpointWorker
	dispatch                      func(func())
	responder                     func(func(bool))
	paused, destroying, destroyed bool
}

func NewNativeEndpointLifecycle(worker *NativeEndpointWorker, dispatch func(func()), responder func(func(bool))) (*NativeEndpointLifecycle, error) {
	if worker == nil || dispatch == nil || responder == nil {
		return nil, fmt.Errorf("incomplete endpoint lifecycle")
	}
	return &NativeEndpointLifecycle{worker: worker, dispatch: dispatch, responder: responder}, nil
}
func (l *NativeEndpointLifecycle) Doorbell() {
	if !l.paused && !l.destroying && !l.destroyed {
		l.worker.Doorbell()
	}
}
func (l *NativeEndpointLifecycle) Pause() {
	l.dispatch(func() {
		if l.destroying || l.destroyed {
			return
		}
		if l.paused {
			l.responder(func(bool) {})
			return
		}
		l.paused = true
		done := l.worker.Pause()
		go func() {
			<-done
			l.dispatch(func() {
				if l.destroying || l.destroyed {
					return
				}
				l.responder(func(accepted bool) {
					l.dispatch(func() {
						if !accepted {
							l.paused = false
							l.worker.Resume()
						}
					})
				})
			})
		}()
	})
}
func (l *NativeEndpointLifecycle) Resume() {
	l.dispatch(func() {
		if l.destroying || l.destroyed || !l.paused {
			return
		}
		l.responder(func(accepted bool) {
			l.dispatch(func() {
				if accepted {
					l.paused = false
					l.worker.Resume()
				}
			})
		})
	})
}
func (l *NativeEndpointLifecycle) Destroy() {
	l.dispatch(func() {
		if l.destroyed || l.destroying {
			return
		}
		l.destroying = true
		l.paused = true
		l.worker.Close()
		go func() {
			<-l.worker.Done()
			l.dispatch(func() {
				if l.destroyed {
					return
				}
				l.responder(func(accepted bool) {
					l.dispatch(func() {
						if accepted {
							l.destroyed = true
							l.destroying = false
						} else {
							l.destroying = false
							l.paused = false
							l.worker = nil
						}
					})
				})
			})
		}()
	})
}
func (l *NativeEndpointLifecycle) Active() bool { return !l.paused && !l.destroying && !l.destroyed }

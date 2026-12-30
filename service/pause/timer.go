package pause

import (
	"time"

	"github.com/sagernet/sing/common/x/list"
)

func RegisterTicker(manager Manager, ticker *time.Ticker, duration time.Duration, resume func()) *list.Element[Callback] {
	ready := make(chan struct{})
	callback := manager.RegisterCallback(func(event int) {
		<-ready
		switch event {
		case EventDevicePaused, EventNetworkPause:
			ticker.Stop()
		case EventDeviceWake, EventNetworkWake:
			if manager.IsPaused() {
				return
			}
			if resume != nil {
				resume()
			}
			ticker.Reset(duration)
		}
	})
	if manager.IsPaused() {
		ticker.Stop()
	}
	close(ready)
	return callback
}

package core

import (
	"context"
	"encoding/json"
	"time"
)

// Dimmers powered through a line («Цилиндры» → «Подсветка колонны») come up a few seconds after the line is
// switched on, but don't announce themselves: Zigbee2MQTT notices a mains device only on its next check
// (10 min by default). So after the line goes on, ask each dimmer for its state through Home Assistant's
// MQTT — at 10 s, then a few more times within a minute, until it is available.

type serviceCaller interface {
	CallService(ctx context.Context, domain, service string, data map[string]any) error
}

var wakeAfter = []time.Duration{10 * time.Second, 20 * time.Second, 30 * time.Second, 45 * time.Second, 60 * time.Second}

func (h *Hub) wakeDimmers(lineID string) {
	line := h.P().Nodes[lineID]
	if line == nil {
		return
	}
	start := time.Now()
	for _, after := range wakeAfter {
		time.Sleep(time.Until(start.Add(after)))
		if st, _ := h.State(lineID); st.Value != "on" {
			return // switched off meanwhile
		}
		pending := 0
		for _, d := range line.Dimmers {
			n := h.P().Nodes[line.Segment+"."+d]
			if n == nil || n.Z2M == "" {
				continue
			}
			if st, _ := h.State(n.FullID); st.Available {
				continue
			}
			pending++
			sc, ok := h.Driver(n.Driver).(serviceCaller)
			if !ok {
				continue
			}
			payload, _ := json.Marshal(map[string]string{"state": ""})
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			err := sc.CallService(ctx, "mqtt", "publish", map[string]any{"topic": "zigbee2mqtt/" + n.Z2M + "/get", "payload": string(payload)})
			cancel()
			h.log.Info("dimmer wake-up request", "dimmer", n.FullID, "after", after, "err", err)
		}
		if pending == 0 {
			return
		}
	}
}

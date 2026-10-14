package drivers

import (
	"log/slog"
	"os"
	"sync"
	"testing"
	"time"
)

// A retained burst handled concurrently (as MQTT handlers do) must end with both VFDs available.
func TestVFDRetainedBurst(t *testing.T) {
	for run := 0; run < 50; run++ {
		h := NewJetHubMQTT("kitchen_zb", "tcp://x:1", "", "", false, slog.New(slog.NewTextHandler(os.Stderr, nil)))
		var mu sync.Mutex
		got := map[string]Update{}
		h.mu.Lock()
		h.sink = func(u Update) { mu.Lock(); got[u.Ref] = u; mu.Unlock() }
		h.online = func(bool) {}
		h.mu.Unlock()
		var wg sync.WaitGroup
		for _, sl := range []string{"12", "10"} {
			for _, m := range [][2]string{{"8192", "1250"}, {"8194", "128"}, {"8195", "0"}, {"8449", "0"}, {"8450", "0"}, {"online", "true"}} {
				wg.Add(1)
				go func(topic, v string) { defer wg.Done(); h.onMessage(topic, v, true) }("kitchen/modbus/"+sl+"/"+m[0], m[1])
			}
		}
		wg.Add(1)
		go func() { defer wg.Done(); h.onMessage("kitchen/modbus/bridge/state", "online", true) }()
		wg.Wait()
		time.Sleep(50 * time.Millisecond)
		mu.Lock()
		for _, ref := range []string{"vfd:kitchen/modbus/10", "vfd:kitchen/modbus/12"} {
			if u := got[ref]; !u.Available {
				t.Fatalf("run %d: %s ended %+v", run, ref, u)
			}
		}
		mu.Unlock()
	}
}

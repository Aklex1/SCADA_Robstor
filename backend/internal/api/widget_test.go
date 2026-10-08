package api

import (
	"net/http/httptest"
	"testing"
)

func TestWidgetAllowed(t *testing.T) {
	ok := [][2]string{{"GET", "/api/me"}, {"GET", "/api/widget/tree"}, {"POST", "/api/widget/switch"}, {"POST", "/api/widget/heartbeat"}, {"POST", "/api/nodes/restoran.music.u1/command"}}
	no := [][2]string{{"GET", "/api/plant"}, {"PUT", "/api/devices/x"}, {"POST", "/api/users"}, {"GET", "/api/journal"}, {"POST", "/api/nodes/x/mode"}, {"GET", "/api/ws"}}
	for _, c := range ok {
		if !widgetAllowed(httptest.NewRequest(c[0], c[1], nil)) {
			t.Errorf("%s %s must be allowed", c[0], c[1])
		}
	}
	for _, c := range no {
		if widgetAllowed(httptest.NewRequest(c[0], c[1], nil)) {
			t.Errorf("%s %s must be denied for a widget token", c[0], c[1])
		}
	}
	if !nodeOn("cover", "open") || nodeOn("cover", "closed") || !nodeOn("climate", "heat") || nodeOn("climate", "off") || !nodeOn("relay", "on") {
		t.Error("nodeOn")
	}
}

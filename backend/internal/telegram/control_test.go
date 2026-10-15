package telegram

import (
	"testing"

	"scada/internal/store"
)

func TestMayControl(t *testing.T) {
	g := store.TgUser{CanControl: true, Controllers: []string{"alex_mlr_dev", "paveval"}}
	if !mayControl(g, tgFrom{Username: "Paveval"}) || !mayControl(g, tgFrom{Username: "alex_mlr_dev"}) {
		t.Error("listed people must control")
	}
	if mayControl(g, tgFrom{Username: "someone", ID: 42}) || mayControl(g, tgFrom{}) {
		t.Error("others must not control")
	}
	if !mayControl(store.TgUser{CanControl: true}, tgFrom{Username: "x"}) || mayControl(store.TgUser{}, tgFrom{Username: "paveval"}) {
		t.Error("empty list = everyone of a controlling chat; no control = nobody")
	}
}

func TestIsSuper(t *testing.T) {
	b := &Bot{cfg: Config{SuperUsers: []string{"alex_mlr_dev", "@Paveval", "12345"}}}
	for _, f := range []tgFrom{{Username: "Alex_mlr_dev"}, {Username: "paveval"}, {ID: 12345}} {
		if !b.isSuper(f) {
			t.Errorf("%+v must have full access", f)
		}
	}
	if b.isSuper(tgFrom{Username: "someone", ID: 7}) || b.isSuper(tgFrom{}) {
		t.Error("others must not")
	}
}

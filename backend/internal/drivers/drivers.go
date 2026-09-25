// Package drivers talks to field controllers. Every driver pushes state
// updates keyed by its own "ref" and executes commands for a target.
package drivers

import (
	"context"
	"strconv"
)

type Update struct {
	Ref       string
	Value     string   // normalized: on/off, open/closed/opening/closing, hvac mode, raw text
	Num       *float64 // numeric value for sensors / climate current temp
	Attrs     map[string]any
	Available bool
}

type Sink func(Update)

type Target struct {
	Kind    string
	Ref     string
	Actions map[string]string
}

type Command struct {
	Action string `json:"action"` // on | off | toggle | open | close | stop | up | down | set_temperature | set_hvac_mode | set_speed
	Value  any    `json:"value,omitempty"`
}

// Resyncer re-delivers current values of all watched refs (after new refs were added at runtime).
type Resyncer interface{ Resync() }

// Browser lists what a controller offers, for the "add device" wizard.
type Browser interface {
	Browse(ctx context.Context) ([]Entity, error)
}

type Entity struct {
	Ref   string `json:"ref"`
	Name  string `json:"name"`
	State string `json:"state"`
	Kind  string `json:"kind"` // suggested SCADA kind
	Group string `json:"group,omitempty"`
}

type Driver interface {
	Name() string
	// Watch registers refs of interest before Run.
	Watch(refs []string)
	Run(ctx context.Context, sink Sink, online func(bool))
	Command(ctx context.Context, t Target, c Command) error
}

func parseNum(s string) *float64 {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return nil
	}
	return &f
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case string:
		f, err := strconv.ParseFloat(x, 64)
		return f, err == nil
	}
	return 0, false
}

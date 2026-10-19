package core

import (
	"context"
	"encoding/json"
	"time"
)

// Decision log of the scenarios: what each regulator saw, what it decided and the state of its outputs —
// written when anything of it changes and at least every 5 minutes (store: auto_log, kept a year).

type decision struct {
	Value    *float64                    `json:"value,omitempty"`   // input (temperature …)
	SP       *float64                    `json:"sp,omitempty"`      // setpoint used
	Action   string                      `json:"action"`            // what the scenario does now
	Warning  string                      `json:"warning,omitempty"` // why it can't / waits
	Enabled  bool                        `json:"enabled"`           // scenario switched on
	InputAge map[string]int              `json:"input_age_s"`       // seconds since each input updated
	Outputs  map[string][]decisionOutput `json:"outputs"`           // role -> devices
	Params   map[string]any              `json:"params"`            // thresholds etc.
}

type decisionOutput struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Value string `json:"value"`
	Auto  bool   `json:"auto"`
	Avail bool   `json:"available"`
}

type logMark struct {
	sig string
	at  time.Time
}

func (e *Engine) logDecisions(ctx context.Context, list []*Automation, status map[int64]AutoStatus, now time.Time) {
	if e.hub.Store == nil {
		return
	}
	p := e.hub.P()
	for _, a := range list {
		if a.Type == "lighting" || a.Type == "tg_notify" {
			continue // not regulators
		}
		st := status[a.ID]
		d := decision{Value: st.Value, SP: st.SP, Action: st.Action, Warning: st.Warning, Enabled: a.Enabled,
			InputAge: map[string]int{}, Outputs: map[string][]decisionOutput{}, Params: a.Params}
		for role, id := range a.Inputs {
			if s, ok := e.hub.State(id); ok && !s.Updated.IsZero() {
				d.InputAge[role] = int(now.Sub(s.Updated).Seconds())
			}
		}
		for role, ids := range a.Outputs {
			for _, id := range ids {
				s, _ := e.hub.State(id)
				name := id
				if n := p.Nodes[id]; n != nil {
					name = n.Name
				}
				d.Outputs[role] = append(d.Outputs[role], decisionOutput{ID: id, Name: name, Value: s.Value, Auto: e.hub.IsAuto(id), Avail: s.Available})
			}
		}
		// signature without the ageing / slowly drifting numbers: a change of decision or outputs is logged at once
		sigData := struct {
			A, W string
			E    bool
			O    map[string][]decisionOutput
			SP   *float64
		}{d.Action, d.Warning, d.Enabled, d.Outputs, d.SP}
		b, _ := json.Marshal(sigData)
		sig := string(b)
		e.mu.Lock()
		if e.logMarks == nil {
			e.logMarks = map[int64]logMark{}
		}
		last := e.logMarks[a.ID]
		due := last.sig != sig || now.Sub(last.at) >= 5*time.Minute
		if due {
			e.logMarks[a.ID] = logMark{sig, now}
		}
		e.mu.Unlock()
		if !due {
			continue
		}
		if err := e.hub.Store.InsertAutoLog(ctx, now, a.ID, a.Name, a.Type, a.Location, d); err != nil {
			e.log.Warn("auto_log", "err", err)
		}
	}
	// keep a year
	e.mu.Lock()
	prune := now.Sub(e.logPruned) > 24*time.Hour
	if prune {
		e.logPruned = now
	}
	e.mu.Unlock()
	if prune {
		go e.hub.Store.PruneAutoLog(context.Background(), now.AddDate(-1, 0, 0))
	}
}

package codex

import (
	"encoding/json"
	"path"
	"strings"

	"github.com/thevibeworks/ccx/internal/parser"
)

// threadWatch reads what a rollout says about the thread as a whole: where
// it stands, and at what speed its requests are served. Both parsers feed it
// every record, so a list and a page agree.
type threadWatch struct {
	parser.Standing
	speed string // the service tier in force, "" for the standard one
}

func (w *threadWatch) event(kind string, payload json.RawMessage) {
	switch kind {
	case "task_started", "turn_started":
		w.Worked(true)
	case "task_complete", "turn_complete", "turn_aborted":
		w.Ended()
	case "thread_settings_applied":
		var set struct {
			Settings struct {
				Tier *string `json:"service_tier"`
			} `json:"thread_settings"`
		}
		if json.Unmarshal(payload, &set) != nil || set.Settings.Tier == nil {
			return
		}
		if w.speed = strings.ToLower(*set.Settings.Tier); w.speed == "default" || w.speed == "auto" {
			w.speed = ""
		}
	}
}

// spawned is the thread that started this one as a helper, and the name it
// was given: the last part of its path ("/root/jump_reader"), which says what
// it was for, else its nickname. A review is linked by reviewOf instead.
func (m sessionMetaPayload) spawned() (parent, name string) {
	if m.reviewOf() != "" {
		return "", ""
	}
	var source struct {
		Subagent struct {
			Spawn struct {
				Parent   string  `json:"parent_thread_id"`
				Path     string  `json:"agent_path"`
				Nickname *string `json:"agent_nickname"`
			} `json:"thread_spawn"`
		} `json:"subagent"`
	}
	if json.Unmarshal(m.Source, &source) != nil { // "cli": a person started it
		return "", ""
	}
	spawn := source.Subagent.Spawn
	if parent = spawn.Parent; parent == "" {
		return "", ""
	}
	if name = path.Base(spawn.Path); name == "." || name == "/" || name == "root" {
		name = ""
	}
	if name == "" && spawn.Nickname != nil {
		name = *spawn.Nickname
	}
	return parent, name
}

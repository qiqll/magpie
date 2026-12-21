package gui

// The accounts' containers (claudectr, docs/subsystems/claude-containers.md)
// in the window: the Claude Code editor shows each account's container
// and its state, nothing to set (the owner's call, 2026-12-07: the file
// and `magpie claude-ctr` set them).

import (
	"net/http"

	"github.com/yetone/magpie/internal/claudectr"
	"github.com/yetone/magpie/internal/gateway"
)

func claudeCtrRoutes(mux *http.ServeMux) {
	// what `magpie claude-ctr status` says: whether the file turns them
	// on, why none runs from here, and each account's container's state
	mux.HandleFunc("GET /api/claude/containers", func(rw http.ResponseWriter, r *http.Request) {
		c, err := claudectr.Load()
		if err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, claudectr.StatusOf(r.Context(), c, gateway.Version))
	})
}

// claudeModeJSON is /api/claude/mode's answer: with ctr when
// claude-containers.json turns the containers on (or can't be read), so
// the editor asks for their state only then; and, when a new Claude
// account signs in in a container here, the time zone and language its
// container takes from the file unless the sign-in names others.
func claudeModeJSON() any {
	c, err := claudectr.Load()
	m := struct {
		gateway.ClaudeMode
		Ctr       bool   `json:"ctr,omitempty"`
		SignInCtr bool   `json:"signInCtr,omitempty"`
		CtrTZ     string `json:"ctrTZ,omitempty"`
		CtrLang   string `json:"ctrLang,omitempty"`
	}{ClaudeMode: gateway.ClaudeModeNow(), Ctr: err != nil || c.Enabled}
	if err == nil && c.SignInInContainer() {
		m.SignInCtr = true
		m.CtrTZ, m.CtrLang = claudectr.SignInDefaults(c)
	}
	return m
}

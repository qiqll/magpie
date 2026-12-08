package claudectr

import (
	"context"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// AccountState is an account in claude-containers.json, as the GUI shows
// it: whether it runs in a container, and that container's state.
type AccountState struct {
	Email string `json:"email"`
	// Container is the account's container's name, "" when the account
	// runs on this machine
	Container string `json:"container,omitempty"`
	// State is docker's word for it (running, exited…), "" when none is
	// made yet
	State string `json:"state,omitempty"`
	// Error is why its runs fail now (no tools, docker not answering), ""
	// for none known
	Error string `json:"error,omitempty"`
}

// Status is the accounts' containers as the GUI shows them; settings are
// the file's and `magpie claude-ctr`'s (the owner's call, 2026-12-07).
type Status struct {
	On bool `json:"on"`
	// Problem is why no container runs from this magpie at all
	Problem  string         `json:"problem,omitempty"`
	Accounts []AccountState `json:"accounts"`
}

// StatusOf is c's accounts and their containers' states, docker asked
// for each at once. version is this magpie's.
func StatusOf(ctx context.Context, c Config, version string) Status {
	s := Status{On: c.Enabled, Accounts: []AccountState{}}
	if !c.Enabled {
		return s
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if !HostOK {
		s.Problem = "Claude accounts run in containers on a Linux host only"
	} else if err := HostReady(ctx, c); err != nil {
		s.Problem = err.Error()
	}
	emails := make([]string, 0, len(c.Accounts))
	for e := range c.Accounts {
		emails = append(emails, e)
	}
	slices.Sort(emails)
	s.Accounts = make([]AccountState, len(emails))
	var wg sync.WaitGroup
	for i, e := range emails {
		a := &s.Accounts[i]
		a.Email = e
		dir := filepath.Join(AccountsDir(), AccountKey(e))
		if _, _, on := c.For(dir); !on {
			continue
		}
		t := ContainerOf(c, e)
		a.Container = t.Name
		if s.Problem != "" {
			continue
		}
		if _, err := NewTarget(c, dir, "", version); err != nil {
			a.Error = err.Error()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			st, err := t.State(ctx)
			a.State = st
			if err != nil && a.Error == "" {
				a.Error = err.Error()
			}
		}()
	}
	wg.Wait()
	return s
}

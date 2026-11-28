package event

import "testing"

func TestStatusAndActionValues(t *testing.T) {
	statuses := map[Status]string{
		StatusDraft:        "draft",
		StatusPreflight:    "preflight",
		StatusRegistration: "registration",
		StatusReady:        "ready",
		StatusRunning:      "running",
		StatusPaused:       "paused",
		StatusFinished:     "finished",
		StatusArchived:     "archived",
	}
	for s, want := range statuses {
		if string(s) != want {
			t.Errorf("status %q, want %q", s, want)
		}
		if !s.Valid() {
			t.Errorf("status %q should be valid", s)
		}
	}
	if Status("bogus").Valid() {
		t.Error(`Status("bogus") should not be valid`)
	}

	actions := map[Action]string{
		ActionPreflight:         "preflight",
		ActionOpenRegistration:  "open_registration",
		ActionCloseRegistration: "close_registration",
		ActionReady:             "ready",
		ActionStart:             "start",
		ActionPause:             "pause",
		ActionResume:            "resume",
		ActionFinish:            "finish",
		ActionArchive:           "archive",
		ActionRevertDraft:       "revert_draft",
	}
	for a, want := range actions {
		if string(a) != want {
			t.Errorf("action %q, want %q", a, want)
		}
	}
}

func TestNextValidTransitions(t *testing.T) {
	cases := []struct {
		current Status
		action  Action
		next    Status
	}{
		{StatusDraft, ActionPreflight, StatusPreflight},
		{StatusDraft, ActionOpenRegistration, StatusRegistration},
		{StatusDraft, ActionArchive, StatusArchived},
		{StatusPreflight, ActionOpenRegistration, StatusRegistration},
		{StatusPreflight, ActionReady, StatusReady},
		{StatusPreflight, ActionRevertDraft, StatusDraft},
		{StatusRegistration, ActionReady, StatusReady},
		{StatusRegistration, ActionRevertDraft, StatusDraft},
		{StatusReady, ActionStart, StatusRunning},
		{StatusReady, ActionRevertDraft, StatusDraft},
		{StatusRunning, ActionPause, StatusPaused},
		{StatusRunning, ActionFinish, StatusFinished},
		{StatusPaused, ActionResume, StatusRunning},
		{StatusPaused, ActionFinish, StatusFinished},
		{StatusFinished, ActionArchive, StatusArchived},
	}
	for _, c := range cases {
		got, ok := Next(c.current, c.action)
		if !ok {
			t.Errorf("Next(%s, %s) rejected, want %s", c.current, c.action, c.next)
			continue
		}
		if got != c.next {
			t.Errorf("Next(%s, %s) = %s, want %s", c.current, c.action, got, c.next)
		}
	}
}

func TestNextInvalidTransitions(t *testing.T) {
	cases := []struct {
		current Status
		action  Action
	}{
		{StatusDraft, ActionStart},
		{StatusDraft, ActionFinish},
		{StatusDraft, ActionResume},
		{StatusPreflight, ActionStart},
		{StatusRegistration, ActionStart},
		{StatusReady, ActionPause},
		{StatusRunning, ActionStart},
		{StatusRunning, ActionRevertDraft},
		{StatusPaused, ActionPause},
		{StatusFinished, ActionStart},
		{StatusFinished, ActionFinish},
		{StatusArchived, ActionArchive},
		{StatusArchived, ActionRevertDraft},
		{Status("bogus"), ActionStart},
		{StatusRunning, Action("bogus")},
	}
	for _, c := range cases {
		if next, ok := Next(c.current, c.action); ok {
			t.Errorf("Next(%s, %s) = %s, want rejection", c.current, c.action, next)
		}
	}
}

func TestCanEdit(t *testing.T) {
	for _, s := range []Status{
		StatusPreflight, StatusRegistration, StatusReady,
		StatusRunning, StatusPaused, StatusFinished, StatusArchived,
	} {
		if CanEdit(s) {
			t.Errorf("CanEdit(%s) = true, want false", s)
		}
	}
	if !CanEdit(StatusDraft) {
		t.Error("CanEdit(draft) = false, want true")
	}
}

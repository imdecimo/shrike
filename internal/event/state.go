package event

type Status string

const (
	StatusDraft        Status = "draft"
	StatusPreflight    Status = "preflight"
	StatusRegistration Status = "registration"
	StatusReady        Status = "ready"
	StatusRunning      Status = "running"
	StatusPaused       Status = "paused"
	StatusFinished     Status = "finished"
	StatusArchived     Status = "archived"
)

type Action string

const (
	ActionPreflight         Action = "preflight"
	ActionOpenRegistration  Action = "open_registration"
	ActionCloseRegistration Action = "close_registration"
	ActionReady             Action = "ready"
	ActionStart             Action = "start"
	ActionPause             Action = "pause"
	ActionResume            Action = "resume"
	ActionFinish            Action = "finish"
	ActionArchive           Action = "archive"
	ActionRevertDraft       Action = "revert_draft"
)

var transitions = map[Status]map[Action]Status{
	StatusDraft:        {ActionPreflight: StatusPreflight, ActionOpenRegistration: StatusRegistration, ActionArchive: StatusArchived},
	StatusPreflight:    {ActionOpenRegistration: StatusRegistration, ActionReady: StatusReady, ActionRevertDraft: StatusDraft},
	StatusRegistration: {ActionReady: StatusReady, ActionRevertDraft: StatusDraft},
	StatusReady:        {ActionStart: StatusRunning, ActionRevertDraft: StatusDraft},
	StatusRunning:      {ActionPause: StatusPaused, ActionFinish: StatusFinished},
	StatusPaused:       {ActionResume: StatusRunning, ActionFinish: StatusFinished},
	StatusFinished:     {ActionArchive: StatusArchived},
}

func (s Status) Valid() bool {
	switch s {
	case StatusDraft, StatusPreflight, StatusRegistration, StatusReady,
		StatusRunning, StatusPaused, StatusFinished, StatusArchived:
		return true
	}
	return false
}

func Next(current Status, action Action) (Status, bool) {
	next, ok := transitions[current][action]
	return next, ok
}

func CanEdit(s Status) bool { return s == StatusDraft }

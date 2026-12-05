package ui

// The view types every template renders: pure data, no markup. A list
// block's Error is non-empty exactly when the read that feeds it failed or
// could not be decoded; the template shows that text instead of rows, never
// an empty table or a zero cost, so a half-rendered block never reads to
// the owner as "nothing happening" instead of "unknown".

// circleView is one pipeline node's stage circle: its state and title
// always, a visible label where the lane shows one (Now's stage id, the
// legend's word for the state).
type circleView struct{ State, Title, Label string }

// chip is one account window's limit chip: its window, status and, when
// the window reports one, when it resets.
type chip struct{ Text, Status, Reset string }

// usagePillView is one account's spend pill.
type usagePillView struct{ ID, Cost24h, Cost7d string }

type accountView struct {
	ID        string
	NoWindows bool
	Chips     []chip
	Pill      usagePillView
}

type healthView struct {
	Error      string
	Status     string
	Revision   string
	AsOf       string
	AsOfTitle  string
	AgentSlots string
	Paused     bool
	Broker     string
	OpenAlerts []string
	Previews   []string
	Accounts   []accountView
}

// countsView is the counter strip; an empty field means its read failed, so
// the template shows no digit rather than a false zero.
type countsView struct {
	Running, Gated, Queued, Failed, Spend, AgentRuns, Slots string
}

type routeView struct{ Model, Effort, Account string }

// nowItem is one Now lane: a running or blocked task.
type nowItem struct {
	TaskID, Title, WorkType string
	Gated                   bool
	Phrase                  string
	PhraseTitle             string
	Context                 string
	Route                   *routeView
	Cost                    string
	Circles                 []circleView
}

type nowView struct {
	Error string
	Items []nowItem
}

// queueCell is one Queue row's non-position cell: its visible text, its
// title attribute, if any, and the value it sorts by when that differs from
// its text.
type queueCell struct{ Text, Title, Value string }

type queueRow struct {
	TaskID, Title string
	Position      int
	Class, Repo   string
	Waiting, Why  queueCell
}

type queueView struct {
	Error string
	Rows  []queueRow
}

type recentRow struct {
	TaskID, Title      string
	Circles            []circleView
	PipelineDone       string
	Outcome            string
	RefShort, RefTitle string
	DurationS          int
	DurationText       string
	Cost, CostValue    string
	FinishedAt         string
}

type recentView struct {
	Error string
	Rows  []recentRow
}

// screenView is the whole screen, page and fragment alike: the data behind
// the one live region.
type screenView struct {
	Health healthView
	Counts countsView
	Now    nowView
	Queue  queueView
	Recent recentView
	Legend []circleView
}

type timelineRow struct {
	Stage                   string
	Attempt                 int
	State                   string
	Created, Started, Ended string
	WaitedS, RunningS       int
	Outcome                 string
	Cost                    string
}

type timelineView struct {
	Rows []timelineRow
}

type gateOption struct{ Text, Label string }

type gateRow struct {
	Kind, State, Question string
	Deadline              string
	Options               []gateOption
}

type gatesView struct {
	Rows []gateRow
}

type taskWaitRow struct{ Text string }

// taskView is the whole /ui/tasks/{id} page: Error non-empty means the
// task's own read failed, so every block shows that message and nothing
// else.
type taskView struct {
	Error                                      string
	ID, Title, State, Outcome, Stage, WorkType string
	RerunOfTaskID                              string
	Created, Updated, Closed                   string
	Timeline                                   timelineView
	Gates                                      gatesView
	Waits                                      []taskWaitRow
	TotalsCost                                 string
	TotalsRunningS, TotalsWaitedS              int
}

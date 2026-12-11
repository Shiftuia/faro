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

// chip is one account window's limit chip: its pool and window, status and, when
// the window reports one, when it resets.
type chip struct{ Text, Status, Reset string }

// usagePillView is one account's spend pill.
type usagePillView struct{ ID, Cost24h, Cost7d string }

type accountView struct {
	ID        string
	Off       bool // a switch turned the account off (read-only here)
	SignedOut bool // its login expired: the router skips it until the owner signs it in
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
	// Halted is the emergency stop's banner text, empty while pause is not 2.
	Halted     string
	Broker     string
	OpenAlerts []string
	Previews   []string
	Accounts   []accountView
}

// countsView is the counter strip; an empty field means its read failed, so
// the template shows no digit rather than a false zero.
type countsView struct {
	Running, Gated, Queued, Backlog, Failed, Spend, AgentRuns, Slots string
}

// nowItem is one Now lane: a running or blocked task.
type nowItem struct {
	TaskID, Title, WorkType string
	Gated                   bool
	Phrase                  string
	PhraseTitle             string
	Context                 string
	Model, Account          queueCell
	Cost, CostValue         string
	PipelineDone            string
	Circles                 []circleView
	// Unavailable is why the task's pipeline cannot be drawn; empty when it can.
	Unavailable string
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

type backlogRow struct {
	TaskID, Title, Class, Repo string
	Age                        queueCell
}

type backlogView struct {
	Error string
	Rows  []backlogRow
	// More is set when the read holds more backlog tasks than one page shows.
	More bool
}

type recentRow struct {
	TaskID, Title      string
	Circles            []circleView
	Unavailable        string
	PipelineDone       string
	Outcome            string
	RefShort, RefTitle string
	RefValue           string
	DurationS          int
	DurationText       string
	Cost, CostValue    string
	FinishedAt         string
	Finished           timeCell
}

type recentView struct {
	Error string
	Rows  []recentRow
}

// screenView is the whole screen, page and fragment alike: the data behind
// the one live region.
type screenView struct {
	Health  healthView
	Counts  countsView
	Now     nowView
	Queue   queueView
	Backlog backlogView
	Recent  recentView
	Legend  []circleView
}

// timeCell is one time as the task page shows it: a short local text, the
// full timestamp as its title and a relative hint.
type timeCell struct{ Text, Title, Hint string }

// waitLine is one wait on the task page: its fixed text and the time it
// names, if any, as a short local time.
type waitLine struct {
	Prefix string
	When   timeCell
}

type gateOption struct {
	Label, Line string
	Recommended bool
}

// gateView is the task's open gate: what it asks and, per option, the
// command line that answers it.
type gateView struct {
	Kind, Question string
	Deadline       timeCell
	Options        []gateOption
}

// logView is the last failed check's log tail, at most logLines lines.
type logView struct{ Stage, Text string }

// historyRow is one stage run: one verdict, its running time and cost. A
// value of "" sorts last.
type historyRow struct {
	Stage                   string
	Attempt                 int
	Verdict, VerdictClass   string
	Detail                  string
	Started                 timeCell
	StartedValue            string
	Duration, DurationValue string
	Cost, CostValue         string
}

// taskView is the whole /ui/tasks/{id} page: Error non-empty means the
// task's own read failed, so the blocks show that message and nothing else.
type taskView struct {
	Error                      string
	ID, Title, WorkType, Repos string
	State, Outcome             string
	RerunOfTaskID              string
	Created, Updated, Closed   timeCell
	Delivery                   timeCell
	Cost, Running              string
	Pipeline, Legend           []circleView
	Unavailable                string
	Gate                       *gateView
	Log                        *logView
	History                    []historyRow
	Waits                      []waitLine
}

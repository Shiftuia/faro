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

// accountView is one row of the accounts block. State is the one word-phrase that overrides the
// reading ("off", "signed out", "limit reached until 15:04", "working", "no data"), empty while the row
// shows its bar; Class styles the row by it. Spend is empty while the 24 h cost is unknown.
type accountView struct {
	ID, CLI, Class, State string
	// Percent is the used share of the most constraining window, empty with no bar.
	Percent, Reset, Age, Spend, SpendTitle string
	// Pools is the line under the row of each pool the account's CLI meters on its own.
	Pools []poolView
}

// poolView is one pool's line under its account's row: Percent is the used share of its most constraining window
// (empty with no bar), State the phrase that overrides it ("limit reached until 15:04", "unknown"), Others the
// other windows as "5h 0%". Class styles the line by its state.
type poolView struct {
	Name, Class, State, Percent, Reset, Age string
	Others                                  []string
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

// nodesView is the Nodes panel; it is drawn only while Present.
type nodesView struct {
	Present bool
	Error   string
	Rows    []nodeRow
}

// nodeRow is one node as the panel shows it. Probe facts are empty until a probe reached the node.
type nodeRow struct {
	ID, Status, Reason string
	Healthy            bool
	CPU, Mem           string
	// Checks are the task seqs of the checks running there, each a link to its task page.
	Checks                       []string
	Load, MemAvailable, DiskFree string
	LastSeen, LastSeenTitle      string
}

// countsView is the counter strip; an empty field means its read failed, so
// the template shows no digit rather than a false zero.
type countsView struct {
	Running, Gated, Queued, Backlog, Failed, Spend, AgentRuns, Slots string
}

// nowItem is one Now lane: a running or blocked task.
type nowItem struct {
	TaskID, Title, WorkType, Tier string
	Seq                           int
	Gated                         bool
	Phrase                        string
	PhraseTitle                   string
	Context                       string
	Model, Account                queueCell
	Cost, CostValue               string
	PipelineDone                  string
	Circles                       []circleView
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
	TaskID, Title, Tier string
	Seq, Position       int
	Class, Repo         string
	Waiting, Why        queueCell
}

type queueView struct {
	Error string
	Rows  []queueRow
}

type backlogRow struct {
	TaskID, Title, Tier, Class, Repo string
	Seq                              int
	Age                              queueCell
}

type backlogView struct {
	Error string
	Rows  []backlogRow
	// More is set when the read holds more backlog tasks than one page shows.
	More bool
}

type recentRow struct {
	TaskID, Title, Tier string
	Seq                 int
	Circles             []circleView
	Unavailable         string
	PipelineDone        string
	Outcome             string
	RefShort, RefTitle  string
	RefValue            string
	DurationS           int
	DurationText        string
	Cost, CostValue     string
	FinishedAt          string
	Finished            timeCell
}

type recentView struct {
	Error string
	Rows  []recentRow
}

// screenView is the whole screen, page and fragment alike: the data behind
// the one live region.
type screenView struct {
	Health  healthView
	Nodes   nodesView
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
	Detail, DetailTitle     string
	Runner, RunnerValue     string
	RunnerTitle             string
	Started                 timeCell
	StartedValue            string
	Duration, DurationValue string
	Cost, CostValue         string
}

// taskView is the whole /ui/tasks/{id} page: Error non-empty means the
// task's own read failed, so the blocks show that message and nothing else.
type taskView struct {
	Error                             string
	ID, Title, WorkType, Tier, Repos  string
	State, Outcome                    string
	RerunOfTaskID                     string
	Created, Updated, Closed          timeCell
	Delivery                          timeCell
	Cost, Estimate, Unpriced, Running string
	Pipeline, Legend                  []circleView
	Unavailable                       string
	Gate                              *gateView
	Log                               *logView
	History                           []historyRow
	Waits                             []waitLine
}

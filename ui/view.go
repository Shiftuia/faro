package ui

// The view types every template renders. Each list block carries its own
// Error: non-empty means the read that feeds it failed or could not be
// decoded, and the template shows that text instead of rows, never an empty
// table or a zero cost: a half-rendered block would otherwise read to the
// owner as "nothing happening" instead of "unknown". TaskID fields are bare
// task ids; the template turns each into the relative link "tasks/<id>", its
// visible text the row's Title, so the owner tells tasks apart without
// reading ids.

type healthView struct {
	Error       string
	Status      string
	Revision    string
	AsOf        string
	AsOfTitle   string
	AgentSlots  string
	Paused      bool
	Broker      string
	EngineLagMs int
	OpenAlerts  []string
	Previews    []string
}

// waitItem is a row's wait text: its first wait, relative to now, with every
// wait's absolute text kept in the title attribute (joined by "; "), so a
// row with several waits still answers "since when" on hover without
// crowding the row with one span per wait.
type waitItem struct{ Text, Title string }

type runningRow struct {
	TaskID, Title               string
	Stage, Kind, State          string
	Since, SinceTitle           string
	RunningS                    int
	CLI, Model, Effort, Account string
	Cost                        string
	Wait                        waitItem
}

type runningView struct {
	Error string
	Rows  []runningRow
}

type waitingTaskRow struct {
	TaskID, Title string
	Position      int
	Class, Tier   string
	Wait          waitItem
}

type waitingRunRow struct {
	TaskID, Title string
	Wait          waitItem
	// RetryContext is "attempt N after <class>" for a run waiting out a
	// retry_backoff, empty otherwise.
	RetryContext string
}

type waitingView struct {
	Error  string
	Errors []string
	Tasks  []waitingTaskRow
	Runs   []waitingRunRow
}

type gateOption struct{ Text, Label string }

type gateRow struct {
	TaskID, Title           string
	Kind, State, Question   string
	Deadline, DeadlineTitle string
	Options                 []gateOption
}

// gatesView, failedView and waitingView carry Errors too: one message per
// per-task detail read that failed, kept beside the rows the other,
// successful reads still produced, so one bad task never blanks the block.
type gatesView struct {
	Error  string
	Errors []string
	Rows   []gateRow
}

type failedRow struct {
	TaskID, Title   string
	Stage, Class    string
	WhenLabel       string
	When, WhenTitle string
}

type failedView struct {
	Error  string
	Errors []string
	Rows   []failedRow
}

type recentRow struct {
	TaskID, Title         string
	State, Outcome, Stage string
	Updated, UpdatedTitle string
}

type recentView struct {
	Error string
	Rows  []recentRow
}

type chip struct{ Text, Status string }

type accountRow struct {
	ID, CLI         string
	Enabled         bool
	Active          string
	Cost24h, Cost7d string
	Chips           []chip
	NoWindows       bool
}

type accountsView struct {
	Error string
	Rows  []accountRow
}

// screenView is the whole /ui/ page.
type screenView struct {
	Health   healthView
	Running  runningView
	Waiting  waitingView
	Gates    gatesView
	Failed   failedView
	Recent   recentView
	Accounts accountsView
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
	Error string
	Rows  []timelineRow
}

type taskWaitRow struct{ Text string }

// taskView is the whole /ui/tasks/{id} page. Error is set only when the
// gating read failed for a reason other than 401, 403 or 404: the page still
// answers 200, with every block empty and this one message.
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

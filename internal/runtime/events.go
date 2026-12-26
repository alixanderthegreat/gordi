package runtime

// TurnEventType says what a TurnEvent reports.
type TurnEventType int

const (
	// TurnEventTextDelta carries a piece of the reply's text.
	TurnEventTextDelta TurnEventType = iota
	// TurnEventThinkingDelta carries a piece of the model's reasoning.
	TurnEventThinkingDelta
	// TurnEventToolStart says a tool call is about to run.
	TurnEventToolStart
	// TurnEventToolDone carries a tool call's result.
	TurnEventToolDone
	// TurnEventUsage carries the turn's token counts so far: sent after each request, and once more
	// at the turn's end.
	TurnEventUsage
	// TurnEventDone ends the turn.
	TurnEventDone
	// TurnEventError reports a failure in the turn.
	TurnEventError
	// TurnEventPermissionAsk asks whether a tool call may run; answer on PermReply.
	TurnEventPermissionAsk
	// TurnEventAskUser puts a question to the user; answer on AskUserReply.
	TurnEventAskUser
	// TurnEventToolDraft says the model is still writing a call's arguments.
	TurnEventToolDraft
	// TurnEventToolProgress reports a long-running tool's progress.
	TurnEventToolProgress
	// TurnEventNote is a line for the user about the turn, in Text: not the model's words.
	TurnEventNote
	// TurnEventWarning says, in Text, something went wrong that the turn goes on past.
	TurnEventWarning
	// TurnEventCompacting says the history is being summarized to fit the context.
	TurnEventCompacting
	// TurnEventCompacted carries, in Text, the summary that replaced the older history.
	TurnEventCompacted
)

// PermDecision is the answer to a TurnEventPermissionAsk.
type PermDecision int

const (
	// PermDecisionAllowOnce lets this one call run.
	PermDecisionAllowOnce PermDecision = iota
	// PermDecisionAllowAlways lets this call and later ones like it run.
	PermDecisionAllowAlways
	// PermDecisionDeny refuses the call (also the answer when nobody was there to ask).
	PermDecisionDeny
	// PermDecisionDenyAndStop refuses the call and ends the turn.
	PermDecisionDenyAndStop
	// PermDecisionDecline is the user's no to this call; the turn goes on without it.
	PermDecisionDecline
)

// TurnEvent is one thing a turn reports as it runs. Which fields are set depends on Type.
type TurnEvent struct {
	Type TurnEventType

	// Text is a text or thinking delta, or a note for the user.
	Text string

	// The tool call the event is about.
	ToolName   string
	ToolInput  string
	ToolArgs   map[string]any
	ToolResult string
	ToolFailed bool

	// Token counts (TurnEventUsage): sums over the turn's requests so far, how many there were,
	// and the latest one's own prompt and cache hit. And how much of a call has been drafted
	// (TurnEventToolDraft).
	InputTokens      int
	OutputTokens     int
	CachedTokens     int
	Calls            int
	LastInputTokens  int
	LastCachedTokens int
	DraftBytes       int

	// Gauge (TurnEventUsage) is the context and cache as the request left them, taken on the turn's goroutine.
	Gauge ContextGauge

	Err error

	// The caller answers a permission question, or a question for the user, on these.
	PermReply    chan PermDecision
	AskUserReply chan string
}

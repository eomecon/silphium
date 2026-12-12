package tui

// Key bindings, defined once. The model reads these constants and the help line
// is built from them, so the two cannot drift apart.
const (
	// keySend submits the input box. Enter sends; a newline inside one message
	// is Ctrl+J (and Shift+Enter on terminals that report it, see newlineKeys).
	keySend = "enter"
	// keyInterrupt cancels the running turn, and quits when idle (second press).
	keyInterrupt = "ctrl+c"
	// keyQuit quits from an idle prompt without the confirmation dance.
	keyQuit = "ctrl+d"
	// keyApprove and keyReject answer a pending dispatch while it is pending.
	keyApprove = "y"
	keyReject  = "n"
)

// newlineKeys insert a line break instead of sending. Ctrl+J works everywhere;
// Shift+Enter only arrives as such from terminals speaking the Kitty keyboard
// protocol, which Bubble Tea enables when the terminal supports it.
var newlineKeys = []string{"ctrl+j", "shift+enter"}

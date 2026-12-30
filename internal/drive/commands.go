package drive

// Command is a slash command that runs from the main input without leaving a screen open.
type Command struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Hint        string `json:"hint"`
}

// Commands are the built-ins checked against Claude Code 2.1.358.
var Commands = []Command{
	{"clear", "Start a new, empty conversation", ""},
	{"compact", "Summarize the conversation to free up context", "[instructions]"},
	{"context", "Show what is filling the context window", ""},
	{"recap", "Summarize where the session stands", ""},
	{"plan", "Turn on plan mode", ""},
	{"model", "Switch the model (also the default for new sessions)", "<" + "alias>"},
	{"effort", "Set how hard Claude thinks", "<level>"},
	{"rename", "Name this session", "<name>"},
	{"color", "Set the session's color", "<color>"},
	{"reload-plugins", "Reload installed plugins", ""},
}

// Excluded open a screen, change the terminal's view or end the session, so Type refuses them bare.
var Excluded = []string{
	"add-dir", "config", "cost", "diff", "effort", "exit", "export", "fast", "feedback", "focus", "goal", "help",
	"hooks", "ide", "login", "logout", "mcp", "memory", "model", "permissions", "plugin", "quit", "release-notes",
	"resume", "rewind", "sandbox", "skills", "stats", "status", "tasks", "theme", "usage",
}

package analytics

// Feature is something the user did. The relay drops names it does not know, so a new
// one goes into relay/names.json too.
type Feature string

const (
	Open           Feature = "open"
	Resume         Feature = "resume"
	Fork           Feature = "fork"
	Jump           Feature = "jump"
	Search         Feature = "search"
	PreviewSearch  Feature = "preview_search"
	Help           Feature = "help"
	Detail         Feature = "detail"
	Stats          Feature = "stats"
	Usage          Feature = "usage"
	Remote         Feature = "remote"
	Phone          Feature = "phone"
	Theme          Feature = "theme"
	Filter         Feature = "filter"
	NextAttention  Feature = "next_attention"
	LineNumbers    Feature = "line_numbers"
	NewSession     Feature = "new_session"
	NewTmuxSession Feature = "new_tmux_session"
	Kill           Feature = "kill"
	Rename         Feature = "rename"
	Pin            Feature = "pin"
	Move           Feature = "move"
	ReorderGroups  Feature = "reorder_groups"
	CopyName       Feature = "copy_name"
	CopyOther      Feature = "copy_other"
	CopyPreview    Feature = "copy_preview"
	Paste          Feature = "paste"
	MarkUnread     Feature = "mark_unread"
	ChangedFiles   Feature = "changed_files"
	OpenEditor     Feature = "open_editor"
	OpenFolder     Feature = "open_folder"
	History        Feature = "history"
	Restore        Feature = "restore"
	CLIList        Feature = "cli_list"
	CLIWait        Feature = "cli_wait"
	CLISend        Feature = "cli_send"
)

// ErrorKind is a kind of error the user saw, never its text.
type ErrorKind string

const (
	ErrConfig         ErrorKind = "config"
	ErrKeys           ErrorKind = "keys"
	ErrConfigWrite    ErrorKind = "config_write"
	ErrSessionScan    ErrorKind = "session_scan"
	ErrStats          ErrorKind = "stats"
	ErrEditor         ErrorKind = "editor"
	ErrNewSession     ErrorKind = "new_session"
	ErrNewTmuxSession ErrorKind = "new_tmux_session"
	ErrResume         ErrorKind = "resume"
	ErrKill           ErrorKind = "kill"
	ErrMove           ErrorKind = "move"
	ErrRestore        ErrorKind = "restore"
	ErrRemote         ErrorKind = "remote"
	ErrUsageLogin     ErrorKind = "usage_login"
	ErrCopy           ErrorKind = "copy"
	ErrPaste          ErrorKind = "paste"
	ErrOther          ErrorKind = "other"
)

// These lists are all a report may name, whatever the file on disk holds. The relay's hold the same.
var (
	features = []Feature{
		Open,
		Resume,
		Fork,
		Jump,
		Search,
		PreviewSearch,
		Help,
		Detail,
		Stats,
		Usage,
		Remote,
		Phone,
		Theme,
		Filter,
		NextAttention,
		LineNumbers,
		NewSession,
		NewTmuxSession,
		Kill,
		Rename,
		Pin,
		Move,
		ReorderGroups,
		CopyName,
		CopyOther,
		CopyPreview,
		Paste,
		MarkUnread,
		ChangedFiles,
		OpenEditor,
		OpenFolder,
		History,
		Restore,
		CLIList,
		CLIWait,
		CLISend,
	}
	errorKinds = []ErrorKind{
		ErrConfig,
		ErrKeys,
		ErrConfigWrite,
		ErrSessionScan,
		ErrStats,
		ErrEditor,
		ErrNewSession,
		ErrNewTmuxSession,
		ErrResume,
		ErrKill,
		ErrMove,
		ErrRestore,
		ErrRemote,
		ErrUsageLogin,
		ErrCopy,
		ErrPaste,
		ErrOther,
	}
	agentNames = []string{"claude", "codex", "pi"}
)

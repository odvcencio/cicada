package studiohttp

// FileCheck is shared by Studio and its agent bridge. The source is supplied
// by the caller. A missing field differs from checking an empty file.
type FileCheck struct {
	Version int     `json:"version"`
	File    string  `json:"file"`
	Source  *string `json:"source"`
}

const FileCheckSchema = "cicada.studio_check_file.v1"

// FileLocation uses the same one-based Unicode scalar columns as Check and
// Studio's Go to line command. A diagnostic without a position has no line.
type FileLocation struct {
	File   string `json:"file,omitempty"`
	Line   int    `json:"line,omitempty"`
	Column int    `json:"column,omitempty"`
}

type FileIssue struct {
	FileLocation
	Severity string        `json:"severity"`
	Code     string        `json:"code"`
	Message  string        `json:"message"`
	Expected string        `json:"expected,omitempty"`
	Found    string        `json:"found,omitempty"`
	Related  *FileLocation `json:"related,omitempty"`
}

type FileCheckResult struct {
	Schema string      `json:"schema"`
	File   string      `json:"file"`
	Valid  bool        `json:"valid"`
	Issues []FileIssue `json:"issues"`
}

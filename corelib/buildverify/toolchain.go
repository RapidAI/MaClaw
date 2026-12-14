package buildverify

import (
	"os"

	"github.com/RapidAI/CodeClaw/corelib/tool"
)

// logonPathDirs is the search list used when the process PATH does not
// contain the reviewed program. Tests replace it. The name being resolved
// always comes from the reviewed command table, never from the model.
var logonPathDirs = defaultLogonPathDirs

// defaultLogonPathDirs reads the machine and user Path values a new logon
// shell would search. A desktop process keeps the PATH it inherited at
// launch, so a toolchain installed afterwards is invisible to LookPath.
// The list is read on each lookup. The reviewed program is still the one
// named in the command table; this only finds that program.
func defaultLogonPathDirs() []string {
	return tool.LogonPathDirs()
}

func defaultLookupReviewedProgram(name string) string {
	path, _ := resolveReviewedProgram(name)
	return path
}

// resolveReviewedProgram returns the program to execute and, when that
// program was found outside the process PATH, the directory that must be
// visible to the child. A name LookPath already resolves is left unchanged
// so Command keeps its own resolution, including batch-file argv.
func resolveReviewedProgram(name string) (path, prependDir string) {
	return tool.ResolveProgram(name, logonPathDirs())
}

// prependPathDir returns a child environment whose PATH starts with dir.
// The existing key's spelling is kept: Windows often stores "Path".
func prependPathDir(dir string) []string {
	return tool.PrependPathDir(os.Environ(), dir)
}

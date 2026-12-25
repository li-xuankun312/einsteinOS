package claudeweb

import (
	"regexp"
	"strings"
)

// probeScope: the text of a tool call a probe of the network is looked for in — none for a
// file the call writes (create_file, str_replace: what runs here writes the file's text and runs
// none of it), and a bash command without the bodies of its here-documents (text fed to a
// command, not commands run). 12/13 07:55:30 u4a7e1aef92's conversation wrote its build.sh with
// create_file; the text held a word the probe pattern takes for a command (host, ping, dig …),
// the file was not written here ("not run here: a probe of the network"), its cat here exited
// 1 where the sandbox's exited 0, and at 08:00:49 the unit failed verification for "no build.sh
// was written". At 07:49:31 and 07:49:35 two of u25c78c49e6's str_replace edits were dropped so.
func probeScope(toolName, command string) string {
	if isCreateFile(toolName) || isStrReplace(toolName) {
		return ""
	}
	run := withoutHeredocBodies(command)
	// a resolver call is code a quoted program runs (python3 -c '…getaddrinfo…'): kept
	return withoutCommentsAndSingleQuoted(run) + "\n" + strings.Join(resolverCallRe.FindAllString(run, -1), "\n")
}

// resolverCallRe: the calls of a program that ask whether a host resolves or answers.
var resolverCallRe = regexp.MustCompile(`getaddrinfo|gethostbyname|create_connection\(`)

// withoutCommentsAndSingleQuoted: a bash command with its comments (a # that begins a word, to
// the end of its line) and the text of its single-quoted strings left out — words a command is
// given or a comment holds, not commands it runs. 12/24 19:16:05 to 19:26:56 nine bash commands
// of u7fb2c42158's conversation 5a56547a were "not run here: a probe of the network" while it
// fixed the cuda_runtime.h include of its build.sh; the kernel said at 19:16:35, 19:22:56 and
// 19:27:03 that its files were those of the last rejected verification and ended it, its words
// "No diff - it's committed. But the kernel doesn't see it".
func withoutCommentsAndSingleQuoted(command string) string {
	var b strings.Builder
	inSingle, inDouble, escaped := false, false, false
	wordStart := true
	rs := []rune(command)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case inSingle:
			if r == '\'' {
				inSingle = false
				b.WriteRune(r)
			}
			continue
		case escaped:
			escaped = false
		case r == '\\':
			escaped = true
		case inDouble:
			if r == '"' {
				inDouble = false
			}
		case r == '\'':
			inSingle = true
		case r == '"':
			inDouble = true
		case r == '#' && wordStart:
			for i < len(rs) && rs[i] != '\n' {
				i++
			}
			if i < len(rs) {
				b.WriteRune('\n')
			}
			wordStart = true
			continue
		}
		b.WriteRune(r)
		wordStart = !inSingle && !inDouble && (r == ' ' || r == '\t' || r == '\n' || r == ';' || r == '&' || r == '|' || r == '(')
	}
	return b.String()
}

// heredocStartRe: a here-document's operator and its delimiter word, quoted or not.
var heredocStartRe = regexp.MustCompile(`<<(-?)\s*(?:'([^']+)'|"([^"]+)"|\\?([A-Za-z_][A-Za-z0-9_]*))`)

// withoutHeredocBodies: the command with the lines of each here-document's body left out, its
// delimiter lines kept.
func withoutHeredocBodies(command string) string {
	type doc struct {
		word string
		tabs bool
	}
	var pending []doc
	var out []string
	for _, line := range strings.Split(command, "\n") {
		if len(pending) > 0 {
			end := line
			if pending[0].tabs {
				end = strings.TrimLeft(line, "\t")
			}
			if end == pending[0].word {
				pending = pending[1:]
				out = append(out, line)
			}
			continue
		}
		out = append(out, line)
		for _, m := range heredocStartRe.FindAllStringSubmatch(line, -1) {
			w := m[2] + m[3] + m[4]
			pending = append(pending, doc{word: w, tabs: m[1] == "-"})
		}
	}
	return strings.Join(out, "\n")
}

package main

// Shell analyser: reads the text of a Bash command, as the guards see it. It does not run anything.

import (
	"errors"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var ErrUnclosedQuote = errors.New("unclosed quote")

func set(words ...string) map[string]bool {
	m := map[string]bool{}
	for _, w := range words {
		m[w] = true
	}
	return m
}

var (
	// Programs that run another command: the real program is behind them.
	wrappers = set("sudo", "env", "command", "exec", "time", "nohup", "nice", "timeout", "watch", "xargs", "stdbuf",
		"setsid", "builtin", "then", "do", "else", "doas", "chronic")
	wrapperOptions = set("-u", "-g", "-n", "-I", "-c", "-s", "-k", "-d", "-i", "-P", "-L", "-E", "-o", "-S")
	shells         = set("bash", "sh", "zsh", "dash", "ksh")
	// Programs that write or remove every file argument; cp and rsync write only the last one.
	writers        = set("tee", "mv", "rm", "truncate", "install", "touch", "ln", "shred", "unlink")
	copiers        = set("cp", "rsync")
	inPlaceEditors = set("sed", "perl", "ruby")

	patternAssignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	patternInPlace    = regexp.MustCompile(`^-[A-Za-z]*i`)
	patternDigits     = regexp.MustCompile(`^[0-9]+$`)
	patternHeredoc    = regexp.MustCompile(`<<-?\s*['"]?(\w+)['"]?`)
	patternSubshell   = regexp.MustCompile("\\$\\(([^()]*)\\)|`([^`]*)`")
	patternSeparators = regexp.MustCompile(`(&&|\|\||[;|&()])`)
)

// program returns the program of a command segment and its arguments, past assignments and wrappers.
func program(words []string) (string, []string) {
	for i := 0; i < len(words); {
		w := words[i]
		if patternAssignment.MatchString(w) { // VAR=value
			i++
			continue
		}
		base := filepath.Base(w)
		if !wrappers[base] {
			return base, words[i+1:]
		}
		i++
		for i < len(words) && (strings.HasPrefix(words[i], "-") || patternDigits.MatchString(words[i]) || patternAssignment.MatchString(words[i])) {
			if wrapperOptions[words[i]] {
				i++
			}
			i++
		}
	}
	return "", nil
}

// linesWithoutHeredoc returns the lines of the command without the bodies of here documents (<<'EOF' ... EOF): they
// are text, not commands.
func linesWithoutHeredoc(command string) []string {
	var out []string
	end := ""
	for _, line := range strings.Split(command, "\n") {
		if end != "" {
			if strings.TrimSpace(line) == end {
				end = ""
			}
			continue
		}
		out = append(out, line)
		if m := patternHeredoc.FindStringSubmatch(line); m != nil {
			end = m[1]
		}
	}
	return out
}

const punctuation = "();<>|&"

// splitWords splits a shell line into words and operators, as the shell reads them: quotes removed, "\" escapes,
// runs of punctuation ("&&", ">>", "|") as separate words, "#" at the start of a word opens a comment.
func splitWords(line string) ([]string, error) {
	var words []string
	var word strings.Builder
	open := false
	flush := func() {
		if open {
			words = append(words, word.String())
			word.Reset()
			open = false
		}
	}
	r := []rune(line)
	for i := 0; i < len(r); i++ {
		c := r[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			flush()
		case c == '#' && !open:
			return words, nil
		case strings.ContainsRune(punctuation, c):
			flush()
			start := i
			for i+1 < len(r) && strings.ContainsRune(punctuation, r[i+1]) {
				i++
			}
			words = append(words, string(r[start:i+1]))
		case c == '\'':
			open = true
			end := slices.Index(r[i+1:], '\'')
			if end < 0 {
				return nil, ErrUnclosedQuote
			}
			word.WriteString(string(r[i+1 : i+1+end]))
			i += end + 1
		case c == '"':
			open = true
			for i++; ; i++ {
				if i >= len(r) {
					return nil, ErrUnclosedQuote
				}
				if r[i] == '"' {
					break
				}
				if r[i] == '\\' && i+1 < len(r) && (r[i+1] == '"' || r[i+1] == '\\') {
					i++
				}
				word.WriteRune(r[i])
			}
		case c == '\\' && i+1 < len(r):
			open = true
			i++
			word.WriteRune(r[i])
		default:
			open = true
			word.WriteRune(c)
		}
	}
	flush()
	return words, nil
}

// isSeparator tells whether the word separates two commands: a run of ";", "&", "|" and parentheses.
func isSeparator(word string) bool {
	return word != "" && strings.Trim(word, ";&|()") == ""
}

// segments returns the commands of a line, each as words.
func segments(line string) [][]string {
	words, err := splitWords(line)
	if err != nil { // unclosed quote: split without the quotes
		words = strings.Fields(patternSeparators.ReplaceAllString(line, " $1 "))
	}
	var out [][]string
	var seg []string
	for _, w := range words {
		if isSeparator(w) {
			if len(seg) > 0 {
				out = append(out, seg)
			}
			seg = nil
			continue
		}
		seg = append(seg, w)
	}
	if len(seg) > 0 {
		out = append(out, seg)
	}
	return out
}

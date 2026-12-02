// Package uci parses UCI command and output lines. It is strictly lexical:
// it classifies lines and extracts structured fields, but never plans or
// executes engine behavior.
package uci

import (
	"sort"
	"strings"
)

// Kind classifies a UCI input line.
type Kind int

const (
	Unknown Kind = iota
	UCI
	IsReady
	SetOption
	UciNewGame
	Position
	Go
	Stop
	PonderHit
	Quit
	Register
	Debug
)

// Classify returns the kind of a UCI command line.
func Classify(line string) Kind {
	fields := strings.Fields(strings.TrimSpace(line))
	if len(fields) == 0 {
		return Unknown
	}
	switch fields[0] {
	case "uci":
		return UCI
	case "isready":
		return IsReady
	case "setoption":
		return SetOption
	case "ucinewgame":
		return UciNewGame
	case "position":
		return Position
	case "go":
		return Go
	case "stop":
		return Stop
	case "ponderhit":
		return PonderHit
	case "quit":
		return Quit
	case "register":
		return Register
	case "debug":
		return Debug
	default:
		return Unknown
	}
}

// ParseSetOption extracts the option name and value from a setoption line.
// UCI option names and values may contain spaces, e.g.
//
//	setoption name Clear Hash
//	setoption name EvalFile value /path/to/net.nnue
func ParseSetOption(line string) (name, value string, ok bool) {
	s := strings.TrimSpace(line)
	if !strings.HasPrefix(s, "setoption") {
		return "", "", false
	}
	s = strings.TrimSpace(s[len("setoption"):])
	if !strings.HasPrefix(s, "name ") {
		return "", "", false
	}
	s = s[len("name "):]
	if i := strings.Index(s, " value "); i >= 0 {
		name = strings.TrimSpace(s[:i])
		value = s[i+len(" value "):]
	} else {
		name = strings.TrimSpace(s)
	}
	if name == "" {
		return "", "", false
	}
	return name, value, true
}

// SetOptionLine renders a setoption command. An empty value means the option
// takes no argument (e.g. "Clear Hash").
func SetOptionLine(name, value string) string {
	if value == "" {
		return "setoption name " + name
	}
	return "setoption name " + name + " value " + value
}

// SetOptionLines renders a map of options in deterministic order.
func SetOptionLines(options map[string]string) []string {
	names := make([]string, 0, len(options))
	for name := range options {
		names = append(names, name)
	}
	sort.Strings(names)
	lines := make([]string, 0, len(names))
	for _, name := range names {
		lines = append(lines, SetOptionLine(name, options[name]))
	}
	return lines
}

// IsBestMove reports whether a UCI output line is a bestmove line.
func IsBestMove(line string) bool {
	return strings.HasPrefix(strings.TrimSpace(line), "bestmove")
}

// IsInfo reports whether a UCI output line is an info line.
func IsInfo(line string) bool {
	return strings.HasPrefix(strings.TrimSpace(line), "info")
}

// IsReadyOK reports whether a UCI output line is readyok.
func IsReadyOK(line string) bool {
	return strings.TrimSpace(line) == "readyok"
}

// IsUCIOK reports whether a UCI output line is uciok.
func IsUCIOK(line string) bool {
	return strings.TrimSpace(line) == "uciok"
}

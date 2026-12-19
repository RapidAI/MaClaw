package llm

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// modelProtocolTokenMaxRunes bounds the name inside one reserved token.
// Real tokenizer control names are far shorter; the bound keeps a stray
// "<|" in prose from buffering the rest of an answer.
const modelProtocolTokenMaxRunes = 64

const (
	protocolTokenFullBar     = "\uFF5C"
	protocolTokenFullBarRune = '\uFF5C'
	protocolTokenASCIIOpen   = "<|"
	protocolTokenFullOpen    = "<" + protocolTokenFullBar
	protocolTokenASCIIClose  = "|>"
	protocolTokenFullClose   = protocolTokenFullBar + ">"

	// FunctionCallBegin/End delimit a tool-call block the model wrote
	// inline. The payload between them is tool-call JSON, not answer or
	// reasoning prose, so stripping the two marker tokens alone would leak
	// the payload as an empty object or argument text. Both the batch and
	// stream filters therefore drop the whole block.
	protocolTokenFunctionCallBegin = "FunctionCallBegin"
	protocolTokenFunctionCallEnd   = "FunctionCallEnd"
)

type protocolTokenScanState int

const (
	protocolTokenInvalid protocolTokenScanState = iota
	protocolTokenComplete
	protocolTokenIncomplete // only "<" so far: could be token or prose
	protocolTokenOpenPrefix // "<|" or "<｜" with no closer yet
)

// scanModelProtocolTokenAt recognizes a tokenizer-reserved control token at
// the start of s: <|name|> (ASCII bars) or <｜name｜> (full-width bars, as used
// by DeepSeek chat templates such as <｜begin▁of▁sentence｜>). Models decode
// these protocol markers into the content channel; they are wire vocabulary,
// not answer text.
func scanModelProtocolTokenAt(s string) (int, protocolTokenScanState) {
	if len(s) < 1 || s[0] != '<' {
		return 0, protocolTokenInvalid
	}
	if len(s) == 1 {
		return 0, protocolTokenIncomplete
	}
	full := false
	delimLen := 0
	if s[1] == '|' {
		delimLen = 1
	} else if strings.HasPrefix(s[1:], protocolTokenFullBar) {
		full = true
		delimLen = len(protocolTokenFullBar)
	} else if len(s)-1 < len(protocolTokenFullBar) && strings.HasPrefix(protocolTokenFullBar, s[1:]) {
		return 0, protocolTokenIncomplete
	} else {
		return 0, protocolTokenInvalid
	}

	i := 1 + delimLen
	nameRunes := 0
	for {
		if i >= len(s) {
			return 0, protocolTokenOpenPrefix
		}
		r, sz := utf8.DecodeRuneInString(s[i:])
		if sz <= 0 {
			return 0, protocolTokenInvalid
		}
		if full {
			if r == protocolTokenFullBarRune {
				next := i + sz
				if next >= len(s) {
					return 0, protocolTokenOpenPrefix
				}
				if s[next] == '>' {
					if nameRunes == 0 {
						return 0, protocolTokenInvalid
					}
					return next + 1, protocolTokenComplete
				}
				return 0, protocolTokenInvalid
			}
		} else {
			if r == '|' {
				next := i + sz
				if next >= len(s) {
					return 0, protocolTokenOpenPrefix
				}
				if s[next] == '>' {
					if nameRunes == 0 {
						return 0, protocolTokenInvalid
					}
					return next + 1, protocolTokenComplete
				}
				return 0, protocolTokenInvalid
			}
		}
		if r == '<' || r == '>' || r == '\n' || r == '\r' || unicode.IsSpace(r) {
			return 0, protocolTokenInvalid
		}
		nameRunes++
		if nameRunes > modelProtocolTokenMaxRunes {
			return 0, protocolTokenInvalid
		}
		i += sz
	}
}

// protocolTokenControlName returns the name inside a complete reserved token
// s[:end] (<|name|> or <｜name｜>). It returns "" for any other shape.
func protocolTokenControlName(token string) string {
	if strings.HasPrefix(token, protocolTokenASCIIOpen) && strings.HasSuffix(token, protocolTokenASCIIClose) {
		return token[len(protocolTokenASCIIOpen) : len(token)-len(protocolTokenASCIIClose)]
	}
	if strings.HasPrefix(token, protocolTokenFullOpen) && strings.HasSuffix(token, protocolTokenFullClose) {
		return token[len(protocolTokenFullOpen) : len(token)-len(protocolTokenFullClose)]
	}
	return ""
}

// StripModelProtocolTokens removes reserved protocol tokens from an assembled
// string. A FunctionCallBegin/End block is dropped whole (its payload is a tool
// call, not prose); every other token is skipped by itself. The scan is a
// single pass and preserves all surrounding prose.
func StripModelProtocolTokens(s string) string {
	if s == "" || !strings.Contains(s, "<") {
		return s
	}
	if !strings.Contains(s, protocolTokenASCIIOpen) && !strings.ContainsRune(s, protocolTokenFullBarRune) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	changed := false
	inFunctionCall := false
	for i := 0; i < len(s); {
		if s[i] != '<' {
			j := strings.IndexByte(s[i:], '<')
			if j < 0 {
				if !inFunctionCall {
					b.WriteString(s[i:])
				} else {
					changed = true
				}
				break
			}
			if !inFunctionCall {
				b.WriteString(s[i : i+j])
			} else {
				changed = true
			}
			i += j
			continue
		}
		end, state := scanModelProtocolTokenAt(s[i:])
		switch state {
		case protocolTokenComplete:
			switch protocolTokenControlName(s[i : i+end]) {
			case protocolTokenFunctionCallBegin:
				inFunctionCall = true
			case protocolTokenFunctionCallEnd:
				inFunctionCall = false
			}
			i += end
			changed = true
		case protocolTokenOpenPrefix:
			// An unterminated reserved token at the end is a cut protocol
			// fragment, not prose. Drop it rather than leak it.
			changed = true
			i = len(s)
		default:
			if inFunctionCall {
				changed = true
			} else {
				b.WriteByte('<')
			}
			i++
		}
	}
	if !changed {
		return s
	}
	return b.String()
}

// modelProtocolTokenStreamFilter removes reserved protocol tokens while they
// arrive in deltas, holding a possible token prefix until the next delta.
type modelProtocolTokenStreamFilter struct {
	downstream     TokenCallback
	pending        strings.Builder
	inFunctionCall bool
}

func newModelProtocolTokenStreamFilter(downstream TokenCallback) *modelProtocolTokenStreamFilter {
	if downstream == nil {
		return nil
	}
	return &modelProtocolTokenStreamFilter{downstream: downstream}
}

// FilterModelProtocolTokens wraps a visible or reasoning token callback so
// tokenizer control tokens never reach the host. flush must run at end of
// stream; it drops an unterminated reserved-token prefix.
func FilterModelProtocolTokens(downstream TokenCallback) (write func(string), flush func()) {
	f := newModelProtocolTokenStreamFilter(downstream)
	if f == nil {
		return func(string) {}, func() {}
	}
	return f.Write, f.Flush
}

func (f *modelProtocolTokenStreamFilter) Write(delta string) {
	if f == nil || f.downstream == nil || delta == "" {
		return
	}
	if strings.HasPrefix(delta, "\x02") {
		f.pending.Reset()
		f.inFunctionCall = false
		f.downstream("\x02")
		rest := delta[1:]
		if rest != "" {
			f.Write(rest)
		}
		return
	}
	if f.pending.Len() == 0 && !f.inFunctionCall && strings.IndexByte(delta, '<') < 0 {
		f.downstream(delta)
		return
	}
	f.pending.WriteString(delta)
	f.drain(false)
}

func (f *modelProtocolTokenStreamFilter) Flush() {
	if f == nil || f.downstream == nil {
		return
	}
	f.drain(true)
}

func (f *modelProtocolTokenStreamFilter) emit(s string) {
	if s != "" && f.downstream != nil {
		f.downstream(s)
	}
}

func (f *modelProtocolTokenStreamFilter) drain(force bool) {
	s := f.pending.String()
	if s == "" {
		return
	}
	// Walk the pending text once; only the unconsumed tail is written back.
	// Rewriting pending on every '<' made markup-heavy deltas quadratic.
	pos := 0
	for pos < len(s) {
		idx := strings.IndexByte(s[pos:], '<')
		if idx < 0 {
			if !f.inFunctionCall {
				f.emit(s[pos:])
			}
			pos = len(s)
			break
		}
		if idx > 0 {
			if !f.inFunctionCall {
				f.emit(s[pos : pos+idx])
			}
			pos += idx
		}
		end, state := scanModelProtocolTokenAt(s[pos:])
		switch state {
		case protocolTokenComplete:
			switch protocolTokenControlName(s[pos : pos+end]) {
			case protocolTokenFunctionCallBegin:
				f.inFunctionCall = true
			case protocolTokenFunctionCallEnd:
				f.inFunctionCall = false
			}
			pos += end
		case protocolTokenOpenPrefix:
			if !force {
				f.pending.Reset()
				f.pending.WriteString(s[pos:])
				return
			}
			// End of stream inside a protocol token: drop the fragment.
			// An open FunctionCall block stays suppressed through its end.
			pos = len(s)
		case protocolTokenIncomplete:
			if !force {
				f.pending.Reset()
				f.pending.WriteString(s[pos:])
				return
			}
			if !f.inFunctionCall {
				f.emit("<")
			}
			pos = len(s)
		default:
			if !f.inFunctionCall {
				f.emit("<")
			}
			pos++
		}
	}
	f.pending.Reset()
}

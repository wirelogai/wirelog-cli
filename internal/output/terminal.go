package output

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Results hold names and values that any visitor of a tracked website can choose.
// Printed as they are, control characters in them could rewrite the screen, set the
// clipboard, or make a link look like another. Everything the CLI prints passes one
// of the functions here.

// EscapeTerminal returns s on one line, with control characters visible.
func EscapeTerminal(s string) string {
	return escape(s, func(r rune) bool { return isUnsafe(r) || r == '\n' || r == '\t' })
}

// EscapeText is EscapeTerminal for text that may have lines and tabs.
func EscapeText(s string) string {
	return escape(strings.ReplaceAll(s, "\r\n", "\n"), isUnsafe)
}

// CopyText copies text of any length from r to w like EscapeText does. A string in
// JSON keeps its meaning, because JSON uses the same escapes.
func CopyText(w io.Writer, r io.Reader) error {
	in, out := bufio.NewReader(r), bufio.NewWriter(w)
	for {
		line, readErr := in.ReadString('\n')
		_, err := out.WriteString(EscapeText(line))
		if err != nil {
			return fmt.Errorf("write output: %w", err)
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return errors.Join(fmt.Errorf("read response: %w", readErr), out.Flush())
		}
	}
	err := out.Flush()
	if err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	return nil
}

// markdownEscaper keeps a value inside its table cell. The backslash is escaped
// too, or one at the end of a value would undo the escaping after it.
var markdownEscaper = strings.NewReplacer(`\`, `\\`, "|", `\|`, "`", "\\`", "[", `\[`, "<", `\<`, "\r\n", " ", "\n", " ", "\r", " ", "\t", " ")

// MarkdownText returns a value as one line of plain Markdown text.
func MarkdownText(s string) string {
	return EscapeTerminal(markdownEscaper.Replace(s))
}

func escape(s string, unsafe func(rune) bool) string {
	s = strings.ToValidUTF8(s, string(utf8.RuneError))
	if !strings.ContainsFunc(s, unsafe) {
		return s
	}
	var escaped strings.Builder
	for _, r := range s {
		if unsafe(r) {
			fmt.Fprintf(&escaped, `\u%04x`, r)
		} else {
			escaped.WriteRune(r)
		}
	}
	return escaped.String()
}

// isUnsafe reports control characters, except newline and tab, and the marks that
// change the direction of text.
func isUnsafe(r rune) bool {
	return unicode.IsControl(r) && r != '\n' && r != '\t' || unicode.Is(unicode.Bidi_Control, r)
}

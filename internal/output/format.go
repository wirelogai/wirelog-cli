// Package output handles rendering CLI results in multiple formats.
package output

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"golang.org/x/term"
)

// Format represents an output format.
type Format string

const (
	FormatAuto     Format = "auto"
	FormatTable    Format = "table"
	FormatJSON     Format = "json"
	FormatCSV      Format = "csv"
	FormatMarkdown Format = "markdown"
)

// Detect returns table if stdout is a TTY, json otherwise.
func Detect() Format {
	if term.IsTerminal(int(os.Stdout.Fd())) {
		return FormatTable
	}
	return FormatJSON
}

// ResolveFormat resolves "auto" to a concrete format.
func ResolveFormat(f Format) Format {
	if f == FormatAuto || f == "" {
		return Detect()
	}
	return f
}

// ServerFormat maps a CLI output format to the server's format parameter.
func ServerFormat(f Format) string {
	switch f {
	case FormatMarkdown:
		return "llm"
	case FormatCSV:
		return "csv"
	default:
		return "json"
	}
}

// PrintQueryResult renders query results to the writer.
// For table format, it parses the JSON and renders a styled table.
// For json/csv/markdown, it writes the server's response with control characters escaped.
func PrintQueryResult(w io.Writer, format Format, data []byte, noColor bool) error {
	switch format {
	case FormatTable:
		return printQueryTable(w, data, noColor)
	case FormatJSON:
		var pretty bytes.Buffer
		err := json.Indent(&pretty, bytes.TrimSpace(data), "", "  ")
		if err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
		_, err = fmt.Fprintln(w, EscapeText(pretty.String()))
		return err
	default:
		text := EscapeText(string(data))
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		_, err := io.WriteString(w, text)
		return err
	}
}

// PrintStructured renders non-query data (projects, health, etc.) in the given format.
func PrintStructured(w io.Writer, format Format, headers []string, rows [][]string, noColor bool) error {
	switch format {
	case FormatTable:
		return printTable(w, headers, rows, noColor)
	case FormatJSON:
		return printStructuredJSON(w, headers, rows)
	case FormatCSV:
		return printCSV(w, headers, rows)
	default:
		return printTable(w, headers, rows, noColor)
	}
}

// PrintSingle renders a single object as JSON or key-value pairs.
func PrintSingle(w io.Writer, format Format, data map[string]string, noColor bool) error {
	switch format {
	case FormatJSON:
		return PrintRawJSON(w, data)
	default:
		return printKeyValue(w, data, noColor)
	}
}

// PrintRawJSON prints a pre-formed JSON value with indentation.
func PrintRawJSON(w io.Writer, v any) error {
	var text strings.Builder
	enc := json.NewEncoder(&text)
	enc.SetIndent("", "  ")
	err := enc.Encode(v)
	if err != nil {
		return fmt.Errorf("encode output: %w", err)
	}
	_, err = io.WriteString(w, EscapeText(text.String()))
	return err
}

func printStructuredJSON(w io.Writer, headers []string, rows [][]string) error {
	result := make([]map[string]string, 0, len(rows))
	for _, row := range rows {
		obj := make(map[string]string, len(headers))
		for i, h := range headers {
			if i < len(row) {
				obj[h] = row[i]
			}
		}
		result = append(result, obj)
	}
	return PrintRawJSON(w, result)
}

var signedNumber = regexp.MustCompile(`^[+-]?\d+(\.\d+)?$`)

// csvText marks a value that a spreadsheet would run as a formula as text, with an
// apostrophe, as the server does in the results of queries.
func csvText(s string) string {
	start := strings.TrimSpace(EscapeText(s))
	if start == "" || signedNumber.MatchString(start) || !strings.ContainsRune("=+-@＝＋－＠", []rune(start)[0]) {
		return s
	}
	return "'" + s
}

func printCSV(w io.Writer, headers []string, rows [][]string) error {
	var text strings.Builder
	cw := csv.NewWriter(&text)
	err := cw.Write(headers)
	if err != nil {
		return err
	}
	for _, row := range rows {
		cells := make([]string, len(row))
		for i, cell := range row {
			cells[i] = csvText(cell)
		}
		err = cw.Write(cells)
		if err != nil {
			return err
		}
	}
	cw.Flush()
	err = cw.Error()
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, EscapeText(text.String()))
	return err
}

func printQueryTable(w io.Writer, data []byte, noColor bool) error {
	var resp struct {
		Columns   []string         `json:"columns"`
		Rows      []map[string]any `json:"rows"`
		Total     int              `json:"total"`
		ElapsedMs int64            `json:"elapsed_ms"`
		Mode      string           `json:"mode"`
	}
	err := json.Unmarshal(data, &resp)
	if err != nil {
		return fmt.Errorf("decode table response: %w", err)
	}

	if len(resp.Rows) == 0 {
		_, err = fmt.Fprintln(w, dim("No results.", noColor))
		return err
	}

	headers := resp.Columns
	if len(headers) == 0 && len(resp.Rows) > 0 {
		for k := range resp.Rows[0] {
			headers = append(headers, k)
		}
	}

	rows := make([][]string, 0, len(resp.Rows))
	for _, row := range resp.Rows {
		r := make([]string, len(headers))
		for i, h := range headers {
			r[i] = formatAny(row[h])
		}
		rows = append(rows, r)
	}

	err = printTable(w, headers, rows, noColor)
	if err != nil {
		return err
	}

	// Footer
	footer := fmt.Sprintf("%d rows", len(resp.Rows))
	if resp.Total > len(resp.Rows) {
		footer += fmt.Sprintf(" of %d total", resp.Total)
	}
	if resp.ElapsedMs > 0 {
		footer += fmt.Sprintf(" · %dms", resp.ElapsedMs)
	}
	_, err = fmt.Fprintln(w, dim(footer, noColor))
	return err
}

func formatAny(v any) string {
	if v == nil {
		return ""
	}
	switch val := v.(type) {
	case string:
		return val
	case float64:
		if val == float64(int64(val)) {
			return fmt.Sprintf("%d", int64(val))
		}
		return fmt.Sprintf("%.2f", val)
	case bool:
		if val {
			return "true"
		}
		return "false"
	case json.Number:
		return val.String()
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return fmt.Sprintf("%v", v)
		}
		return string(b)
	}
}

func printKeyValue(w io.Writer, data map[string]string, noColor bool) error {
	type safeEntry struct {
		key   string
		value string
	}
	maxKeyLen := 0
	entries := make([]safeEntry, 0, len(data))
	for k, v := range data {
		safeKey := EscapeTerminal(k)
		entries = append(entries, safeEntry{key: safeKey, value: EscapeTerminal(v)})
		if len(safeKey) > maxKeyLen {
			maxKeyLen = len(safeKey)
		}
	}

	for _, entry := range entries {
		label := green(entry.key+":", noColor)
		padding := strings.Repeat(" ", maxKeyLen-len(entry.key)+1)
		_, err := fmt.Fprintf(w, "  %s%s%s\n", label, padding, entry.value)
		if err != nil {
			return err
		}
	}
	return nil
}

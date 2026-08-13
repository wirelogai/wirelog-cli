package output

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestPrintQueryTableEscapesTerminalControls(t *testing.T) {
	malicious := "\x1b]8;;x\x07link\x1b]8;;\x1b\\"
	payload, err := json.Marshal(map[string]any{
		"columns": []string{"name\x1b[2J"},
		"rows": []map[string]any{
			{"name\x1b[2J": malicious},
			{"name\x1b[2J": "line\nnext"},
			{"name\x1b[2J": "tab\tvalue"},
			{"name\x1b[2J": "nul\x00del\x7fc1\u0085"},
		},
		"total": 4,
	})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}

	for _, noColor := range []bool{true, false} {
		var out bytes.Buffer
		err = PrintQueryResult(&out, FormatTable, payload, noColor)
		if err != nil {
			t.Fatalf("print table (noColor=%v): %v", noColor, err)
		}
		got := out.String()
		if strings.Contains(got, malicious) || strings.Contains(got, "\x1b]8;;x") {
			t.Fatalf("raw terminal payload survived (noColor=%v): %q", noColor, got)
		}
		for _, visible := range []string{`\u001b`, `\u0007`, `\u000a`, `\u0009`, `\u0000`, `\u007f`, `\u0085`} {
			if !strings.Contains(got, visible) {
				t.Fatalf("output missing %q (noColor=%v): %q", visible, noColor, got)
			}
		}
	}
}

func TestPrintTablePreservesPrintableUnicode(t *testing.T) {
	var out bytes.Buffer
	err := PrintStructured(&out, FormatTable, []string{"city"}, [][]string{{"Zürich 東京"}}, true)
	if err != nil {
		t.Fatalf("print table: %v", err)
	}
	if !strings.Contains(out.String(), "Zürich 東京") {
		t.Fatalf("printable Unicode changed: %q", out.String())
	}
}

func TestPrintQueryTableRejectsMalformedJSON(t *testing.T) {
	var out bytes.Buffer
	err := PrintQueryResult(&out, FormatTable, []byte("not-json\x1b[2J"), true)
	if err == nil {
		t.Fatal("expected malformed table response error")
	}
	if out.Len() != 0 {
		t.Fatalf("malformed response was written to terminal: %q", out.String())
	}
}

func TestPrintSingleEscapesTerminalControls(t *testing.T) {
	var out bytes.Buffer
	err := PrintSingle(&out, FormatTable, map[string]string{"status\x1b[2J": "bad\rvalue"}, true)
	if err != nil {
		t.Fatalf("print single: %v", err)
	}
	got := out.String()
	if strings.Contains(got, "\x1b[2J") || strings.Contains(got, "bad\rvalue") {
		t.Fatalf("raw terminal control survived: %q", got)
	}
	if !strings.Contains(got, `status\u001b[2J`) || !strings.Contains(got, `bad\u000dvalue`) {
		t.Fatalf("visible escapes missing: %q", got)
	}
}

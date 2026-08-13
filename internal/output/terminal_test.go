package output

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"testing/iotest"
	"unicode"
)

const hostile = "a\x1b]52;c;eA==\x07\u009b31m\x7f\rb\u202ec"

func requireNoControls(t *testing.T, text string) {
	t.Helper()
	for _, r := range text {
		if unicode.IsControl(r) && r != '\n' || unicode.Is(unicode.Bidi_Control, r) {
			t.Fatalf("control character %U in %q", r, text)
		}
	}
}

func TestEveryFormatEscapesControls(t *testing.T) {
	response, err := json.Marshal(map[string]any{"columns": []string{"v"}, "rows": []map[string]any{{"v": hostile}}, "total": 1})
	if err != nil {
		t.Fatal(err)
	}
	for format, data := range map[Format][]byte{
		FormatJSON: response, FormatTable: response,
		FormatCSV: []byte("v\n" + hostile + "\n"), FormatMarkdown: []byte("| v |\n| " + hostile + " |"),
	} {
		var out bytes.Buffer
		if err = PrintQueryResult(&out, format, data, true); err != nil {
			t.Fatalf("%s: %v", format, err)
		}
		requireNoControls(t, out.String())
		if !strings.HasSuffix(out.String(), "\n") {
			t.Fatalf("%s: no newline at the end", format)
		}
	}
	for _, format := range []Format{FormatTable, FormatJSON, FormatCSV} {
		var out bytes.Buffer
		if err = PrintStructured(&out, format, []string{"v"}, [][]string{{hostile}}, true); err != nil {
			t.Fatalf("%s: %v", format, err)
		}
		requireNoControls(t, out.String())
	}
}

// A script that reads the JSON gets exactly what is stored.
func TestEscapedJSONKeepsItsValues(t *testing.T) {
	stored := map[string]any{"v": hostile, "text": "Zürich 東京 👩‍💻\n\t\"\\"}
	response, err := json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	var result, export bytes.Buffer
	if err = PrintQueryResult(&result, FormatJSON, response, true); err != nil {
		t.Fatal(err)
	}
	// The reader returns single bytes, so characters arrive in parts.
	if err = CopyText(&export, iotest.OneByteReader(bytes.NewReader(response))); err != nil {
		t.Fatal(err)
	}
	for _, out := range []*bytes.Buffer{&result, &export} {
		requireNoControls(t, out.String())
		var got map[string]any
		if err = json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got["v"] != stored["v"] || got["text"] != stored["text"] {
			t.Fatalf("got %q, want %q", got, stored)
		}
	}
}

func TestInvalidJSONIsNotPrinted(t *testing.T) {
	var out bytes.Buffer
	if err := PrintQueryResult(&out, FormatJSON, []byte("not json \x1b[2J"), true); err == nil || out.Len() > 0 {
		t.Fatalf("err = %v, printed %q", err, out.String())
	}
}

func TestMarkdownTextStaysInItsCell(t *testing.T) {
	got := MarkdownText("a | b\\|c\r\n# heading `code` [link](x) <img>")
	want := "a \\| b\\\\\\|c # heading \\`code\\` \\[link](x) \\<img>"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestCSVHoldsNoFormulas(t *testing.T) {
	var out bytes.Buffer
	rows := [][]string{{"=1+1", "\t@SUM(1)", "\x1b＝1", "-1+1"}, {"-42.5", "+3", "a=b", ""}}
	if err := PrintStructured(&out, FormatCSV, []string{"a", "b", "c", "d"}, rows, true); err != nil {
		t.Fatal(err)
	}
	want := "a,b,c,d\n'=1+1,'\t@SUM(1),\\u001b＝1,'-1+1\n-42.5,+3,a=b,\n"
	if got := out.String(); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

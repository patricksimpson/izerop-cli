package api

import "testing"

func TestParseContentDispositionFilename(t *testing.T) {
	tests := []struct {
		header string
		want   string
	}{
		{`attachment; filename="report.pdf"`, "report.pdf"},
		{`attachment; filename="report.pdf"; filename*=UTF-8''report.pdf`, "report.pdf"},
		{`attachment; filename*=UTF-8''hello%20world.txt`, "hello world.txt"},
		{`attachment; filename=notes.md`, "notes.md"},
		{`attachment; filename="../../etc/passwd"`, "passwd"},
		{``, ""},
		{`inline`, ""},
	}

	for _, tc := range tests {
		got := parseContentDispositionFilename(tc.header)
		if got != tc.want {
			t.Errorf("parseContentDispositionFilename(%q) = %q, want %q", tc.header, got, tc.want)
		}
	}
}

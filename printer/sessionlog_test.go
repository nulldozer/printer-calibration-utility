package printer

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestSessionLog(t *testing.T) {
	t.Setenv("PCU_LOG_DIR", t.TempDir())
	l, path, err := openSessionLog("/dev/fake", 250000)
	if err != nil {
		t.Fatal(err)
	}
	l.Sent("M155 S1")
	l.Received("ok T:200.00 /210.00 B:60.00 /60.00 @:127 B@:0\r")
	for i := 0; i < 5; i++ {
		l.Event("read error: bad file descriptor")
	}
	l.Close()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	want := []string{
		"# connected to /dev/fake @ 250000 baud",
		"> M155 S1",
		"< ok T:200.00 /210.00 B:60.00 /60.00 @:127 B@:0",
		"# read error: bad file descriptor",
		"# (previous event repeated 4 more times)",
		"# disconnected",
	}
	if len(lines) != len(want) {
		t.Fatalf("got %d lines:\n%s", len(lines), data)
	}
	ts := regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3} `)
	for i, line := range lines {
		if !ts.MatchString(line) {
			t.Errorf("line %d has no timestamp: %q", i, line)
		}
		if got := ts.ReplaceAllString(line, ""); got != want[i] {
			t.Errorf("line %d = %q, want %q", i, got, want[i])
		}
	}
}

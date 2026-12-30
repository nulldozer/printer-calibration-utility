package main

import (
	"fmt"
	"strings"
	"testing"
)

func TestLogBufferSchedulesOnce(t *testing.T) {
	var b logBuffer
	if !b.add("a\n") {
		t.Fatal("first add must schedule an update")
	}
	for i := 0; i < 100; i++ {
		if b.add("b\n") {
			t.Fatal("scheduled a second update while one is outstanding")
		}
	}
	text, replace := b.take()
	if replace || text != "a\n"+strings.Repeat("b\n", 100) {
		t.Fatalf("take = %q, %v", text, replace)
	}
	if !b.add("c\n") {
		t.Fatal("add after take must schedule again")
	}
}

// The text box must hold a bounded, gapless end of the log.
func TestLogBufferLongPrint(t *testing.T) {
	var b logBuffer
	box, replaces := "", 0
	const total = 100000
	for i := 0; i < total; i++ {
		b.add(fmt.Sprintf("line %d\nok", i)) // chunks don't end at line ends
		b.add("\n")
		if i%5 == 0 || i == total-1 {
			text, replace := b.take()
			if replace {
				box = text
				replaces++
			} else {
				box += text
			}
			if n := strings.Count(box, "\n"); n > logMaxLines {
				t.Fatalf("%d lines shown", n)
			}
		}
	}
	var want strings.Builder
	for i := total - 900; i < total; i++ {
		fmt.Fprintf(&want, "line %d\nok\n", i)
	}
	if !strings.HasSuffix(box, want.String()) {
		t.Fatal("the end of the log is wrong")
	}
	if max := 2*total/(logMaxLines-logKeepLines) + 1; replaces == 0 || replaces > max {
		t.Fatalf("%d replaces, want 1..%d", replaces, max)
	}
}

func TestLogBufferBoundedWithoutUIOrNewlines(t *testing.T) {
	var b logBuffer
	for i := 0; i < 3000; i++ {
		b.add(strings.Repeat("x", 1000))
	}
	if len(b.pending) > logMaxBytes {
		t.Fatalf("pending grew to %d bytes", len(b.pending))
	}
	b.take()
	if len(b.shown) > logMaxBytes {
		t.Fatalf("shown grew to %d bytes", len(b.shown))
	}
}

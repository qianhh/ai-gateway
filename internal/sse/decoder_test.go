package sse

import (
	"errors"
	"io"
	"strings"
	"testing"
)

func TestParserFragmentedFrames(t *testing.T) {
	parser := NewParser(64, 256)
	fragments := []string{": keep-alive\n\n", "data: hel", "lo\n", "da", "ta: world\n", "\n"}

	var events []Event
	for _, fragment := range fragments {
		got, err := parser.Feed([]byte(fragment))
		if err != nil {
			t.Fatalf("Feed(%q) error = %v", fragment, err)
		}
		events = append(events, got...)
	}

	if len(events) != 1 {
		t.Fatalf("event count = %d, want 1", len(events))
	}
	if string(events[0].Data) != "hello\nworld" {
		t.Errorf("event data = %q, want %q", events[0].Data, "hello\nworld")
	}
}

func TestParserLineEndingsAndFields(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		wantType  string
		wantData  string
		wantID    string
		wantRetry bool
	}{
		{name: "CRLF", input: "event: update\r\nid: 42\r\ndata: first\r\ndata: second\r\n\r\n", wantType: "update", wantData: "first\nsecond", wantID: "42", wantRetry: false},
		{name: "LF", input: "event: update\ndata: first\ndata: second\n\n", wantType: "update", wantData: "first\nsecond"},
		{name: "CR", input: "event: update\rdata: first\rdata: second\r\r", wantType: "update", wantData: "first\nsecond"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			events, err := Decode(strings.NewReader(tt.input), 64, 256)
			if err != nil {
				t.Fatalf("Decode() error = %v", err)
			}
			if len(events) != 1 {
				t.Fatalf("event count = %d, want 1", len(events))
			}
			event := events[0]
			if event.Type != tt.wantType {
				t.Errorf("event type = %q, want %q", event.Type, tt.wantType)
			}
			if string(event.Data) != tt.wantData {
				t.Errorf("event data = %q, want %q", event.Data, tt.wantData)
			}
			if event.ID != tt.wantID {
				t.Errorf("event ID = %q, want %q", event.ID, tt.wantID)
			}
		})
	}
}

func TestParserCommentsDoNotDispatch(t *testing.T) {
	events, err := Decode(strings.NewReader(": keep-alive\r\n\r\n"), 64, 256)
	if err != nil {
		t.Fatalf("Decode() error = %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("event count = %d, want 0", len(events))
	}
}

func TestParserEOF(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{name: "unterminated line", input: "data: pending"},
		{name: "unterminated event", input: "data: pending\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			events, err := Decode(strings.NewReader(tt.input), 64, 256)
			if err != nil {
				t.Fatalf("Decode() error = %v", err)
			}
			if len(events) != 0 {
				t.Fatalf("event count = %d, want 0", len(events))
			}
		})
	}
}

func TestParserSizeLimits(t *testing.T) {
	t.Run("line", func(t *testing.T) {
		_, err := Decode(strings.NewReader("data: toolong\n\n"), 8, 256)
		if !errors.Is(err, ErrLineTooLarge) {
			t.Fatalf("Decode() error = %v, want ErrLineTooLarge", err)
		}
	})

	t.Run("event", func(t *testing.T) {
		_, err := Decode(strings.NewReader("data: toolong\n\n"), 64, 5)
		if !errors.Is(err, ErrEventTooLarge) {
			t.Fatalf("Decode() error = %v, want ErrEventTooLarge", err)
		}
	})
}

func TestParserMalformedUTF8(t *testing.T) {
	_, err := Decode(strings.NewReader("data: \xff\n\n"), 64, 256)
	if !errors.Is(err, ErrMalformedEvent) {
		t.Fatalf("Decode() error = %v, want ErrMalformedEvent", err)
	}
}

type oneByteReader struct {
	reader io.Reader
}

func (r *oneByteReader) Read(p []byte) (int, error) {
	if len(p) > 1 {
		p = p[:1]
	}
	return r.reader.Read(p)
}

func TestDecoderArbitraryByteFragments(t *testing.T) {
	reader := &oneByteReader{reader: strings.NewReader("data: one\r\ndata: two\r\n\r\n")}
	decoder := NewDecoder(reader, 64, 256)

	event, err := decoder.Next()
	if err != nil {
		t.Fatalf("Next() error = %v", err)
	}
	if string(event.Data) != "one\ntwo" {
		t.Errorf("event data = %q, want %q", event.Data, "one\ntwo")
	}
	if _, err := decoder.Next(); !errors.Is(err, io.EOF) {
		t.Fatalf("Next() error = %v, want io.EOF", err)
	}
}

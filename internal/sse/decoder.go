// Package sse implements bounded incremental Server-Sent Events decoding.
package sse

import (
	"bytes"
	"errors"
	"io"
	"strconv"
	"time"
	"unicode/utf8"
)

var (
	// ErrLineTooLarge indicates that a single SSE line exceeds the configured limit.
	ErrLineTooLarge = errors.New("SSE line exceeds maximum size")
	// ErrEventTooLarge indicates that an accumulated SSE event exceeds the configured limit.
	ErrEventTooLarge = errors.New("SSE event exceeds maximum size")
	// ErrMalformedEvent indicates invalid UTF-8 or another malformed event payload.
	ErrMalformedEvent = errors.New("malformed SSE event")
)

const (
	// DefaultMaxLineSize is the maximum line size used when no positive limit is provided.
	DefaultMaxLineSize = 64 * 1024
	// DefaultMaxEventSize is the maximum event size used when no positive limit is provided.
	DefaultMaxEventSize = 1024 * 1024
)

// Event contains one dispatched Server-Sent Events event.
type Event struct {
	Type string
	Data []byte
	ID   string
	// Retry is nil when the event did not provide a valid retry interval.
	Retry *time.Duration
}

// Parser incrementally parses SSE bytes.
type Parser struct {
	maxLineSize  int
	maxEventSize int

	line      []byte
	data      []byte
	eventType string
	id        string
	retry     *time.Duration
	eventSize int
	skipLF    bool
}

// NewParser creates an incremental SSE parser with explicit size limits.
func NewParser(maxLineSize, maxEventSize int) *Parser {
	if maxLineSize <= 0 {
		maxLineSize = DefaultMaxLineSize
	}
	if maxEventSize <= 0 {
		maxEventSize = DefaultMaxEventSize
	}
	return &Parser{maxLineSize: maxLineSize, maxEventSize: maxEventSize}
}

// Feed parses one byte fragment and returns every event completed by that fragment.
func (p *Parser) Feed(fragment []byte) ([]Event, error) {
	var events []Event
	for _, b := range fragment {
		if p.skipLF {
			p.skipLF = false
			if b == '\n' {
				continue
			}
		}

		switch b {
		case '\r':
			event, err := p.processLine()
			if err != nil {
				return nil, err
			}
			if event != nil {
				events = append(events, *event)
			}
			p.skipLF = true
		case '\n':
			event, err := p.processLine()
			if err != nil {
				return nil, err
			}
			if event != nil {
				events = append(events, *event)
			}
		default:
			if len(p.line) >= p.maxLineSize {
				return nil, ErrLineTooLarge
			}
			p.line = append(p.line, b)
		}
	}
	return events, nil
}

// Finish completes the parser at EOF. Unterminated lines and non-dispatched events are not emitted.
func (p *Parser) Finish() ([]Event, error) {
	p.line = p.line[:0]
	return nil, nil
}

func (p *Parser) processLine() (*Event, error) {
	line := p.line
	p.line = p.line[:0]

	if len(line) == 0 {
		if len(p.data) == 0 {
			p.resetEventMetadata()
			return nil, nil
		}
		data := bytes.TrimSuffix(p.data, []byte{'\n'})
		if !utf8.Valid(data) {
			p.resetEvent()
			return nil, ErrMalformedEvent
		}
		event := &Event{
			Type:  p.eventType,
			Data:  append([]byte(nil), data...),
			ID:    p.id,
			Retry: p.retry,
		}
		p.resetEvent()
		return event, nil
	}

	if line[0] == ':' {
		return nil, nil
	}

	field, value, found := bytes.Cut(line, []byte{':'})
	if !found {
		value = nil
	}
	if len(value) > 0 && value[0] == ' ' {
		value = value[1:]
	}
	if !utf8.Valid(field) || !utf8.Valid(value) {
		p.resetEvent()
		return nil, ErrMalformedEvent
	}

	switch string(field) {
	case "data":
		if len(p.data) > 0 {
			if err := p.addEventSize(1); err != nil {
				return nil, err
			}
			p.data = append(p.data, '\n')
		}
		if err := p.addEventSize(len(value)); err != nil {
			return nil, err
		}
		p.data = append(p.data, value...)
	case "event":
		if err := p.addEventSize(len(value)); err != nil {
			return nil, err
		}
		p.eventType = string(value)
	case "id":
		if !bytes.ContainsRune(value, 0) {
			if err := p.addEventSize(len(value)); err != nil {
				return nil, err
			}
			p.id = string(value)
		}
	case "retry":
		retry, err := strconv.ParseInt(string(value), 10, 64)
		maxRetryMilliseconds := int64(^uint64(0)>>1) / int64(time.Millisecond)
		if err == nil && retry >= 0 && retry <= maxRetryMilliseconds {
			d := time.Duration(retry) * time.Millisecond
			p.retry = &d
		}
	}
	return nil, nil
}

func (p *Parser) addEventSize(n int) error {
	if n > p.maxEventSize-p.eventSize {
		return ErrEventTooLarge
	}
	p.eventSize += n
	return nil
}

func (p *Parser) resetEvent() {
	p.data = p.data[:0]
	p.eventType = ""
	p.id = ""
	p.retry = nil
	p.eventSize = 0
}

func (p *Parser) resetEventMetadata() {
	p.eventType = ""
	p.id = ""
	p.retry = nil
	p.eventSize = 0
}

// Decoder reads and incrementally decodes an SSE stream.
type Decoder struct {
	reader io.Reader
	parser *Parser
	queue  []Event
	done   bool
}

// NewDecoder creates a reader-oriented SSE decoder.
func NewDecoder(reader io.Reader, maxLineSize, maxEventSize int) *Decoder {
	return &Decoder{reader: reader, parser: NewParser(maxLineSize, maxEventSize)}
}

// Next returns the next complete SSE event.
func (d *Decoder) Next() (Event, error) {
	for {
		if len(d.queue) > 0 {
			event := d.queue[0]
			d.queue = d.queue[1:]
			return event, nil
		}
		if d.done {
			return Event{}, io.EOF
		}

		buffer := make([]byte, 4096)
		n, err := d.reader.Read(buffer)
		if n > 0 {
			events, parseErr := d.parser.Feed(buffer[:n])
			if parseErr != nil {
				return Event{}, parseErr
			}
			d.queue = append(d.queue, events...)
			if len(d.queue) > 0 {
				continue
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				d.done = true
				_, finishErr := d.parser.Finish()
				if finishErr != nil {
					return Event{}, finishErr
				}
				continue
			}
			return Event{}, err
		}
		if n == 0 {
			return Event{}, io.ErrNoProgress
		}
	}
}

// Decode reads all complete SSE events from reader.
func Decode(reader io.Reader, maxLineSize, maxEventSize int) ([]Event, error) {
	decoder := NewDecoder(reader, maxLineSize, maxEventSize)
	var events []Event
	for {
		event, err := decoder.Next()
		if errors.Is(err, io.EOF) {
			return events, nil
		}
		if err != nil {
			return nil, err
		}
		events = append(events, event)
	}
}

// Parse is an alias for Decode.
func Parse(reader io.Reader, maxLineSize, maxEventSize int) ([]Event, error) {
	return Decode(reader, maxLineSize, maxEventSize)
}

package protocol

import (
	"bufio"
	"errors"
	"io"
	"strings"
)

var ErrEventSize = errors.New("protocol: SSE event exceeds limit")

type SSEEvent struct {
	Event, ID, Data string
	HasData         bool
	Terminal        bool
	lines           []string
}

func (e SSEEvent) withData(data string) SSEEvent {
	e.Data = data
	e.HasData = true
	return e
}

// splitLine implements SSE's CR, LF and CRLF line endings.
func splitLine(data []byte, eof bool) (int, []byte, error) {
	for i, c := range data {
		switch c {
		case '\n':
			return i + 1, data[:i], nil
		case '\r':
			if i+1 < len(data) {
				if data[i+1] == '\n' {
					return i + 2, data[:i], nil
				}
				return i + 1, data[:i], nil
			}
			if eof {
				return i + 1, data[:i], nil
			}
			return 0, nil, nil
		}
	}
	if eof && len(data) > 0 {
		return len(data), data, nil
	}
	return 0, nil, nil
}

type SSEReader struct {
	scanner *bufio.Scanner
	max     int
	first   bool
	id      string
}

func NewSSEReader(r io.Reader, maxBytes int) *SSEReader {
	s := bufio.NewScanner(r)
	if maxBytes <= 0 {
		maxBytes = 1 << 20
	}
	s.Buffer(make([]byte, min(maxBytes, 4096)), maxBytes+2)
	s.Split(splitLine)
	return &SSEReader{scanner: s, max: maxBytes, first: true}
}

func (s *SSEReader) Read() (SSEEvent, error) {
	e := SSEEvent{ID: s.id}
	var data []string
	size := 0
	for s.scanner.Scan() {
		line := s.scanner.Text()
		if s.first {
			line = strings.TrimPrefix(line, "\uFEFF")
			s.first = false
		}
		if line == "" {
			e.Data = strings.Join(data, "\n")
			e.HasData = len(data) > 0
			return e, nil
		}
		size += len(line) + 1
		if size > s.max {
			return SSEEvent{}, ErrEventSize
		}
		e.lines = append(e.lines, line)
		key, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch key {
		case "data":
			data = append(data, value)
		case "event":
			e.Event = value
		case "id":
			if !strings.ContainsRune(value, 0) {
				s.id, e.ID = value, value
			}
		}
	}
	if err := s.scanner.Err(); err != nil {
		return SSEEvent{}, ErrStream
	}
	return SSEEvent{}, io.EOF
}

func WriteSSE(w io.Writer, e SSEEvent) error {
	e.HasData = e.HasData || e.Data != ""
	var frame strings.Builder
	writeData := func() {
		for _, line := range strings.Split(e.Data, "\n") {
			frame.WriteString("data: ")
			frame.WriteString(line)
			frame.WriteByte('\n')
		}
	}
	if len(e.lines) == 0 {
		if strings.ContainsAny(e.Event+e.ID, "\r\n") || strings.ContainsRune(e.Data, '\r') {
			return ErrStream
		}
		if e.Event != "" {
			frame.WriteString("event: " + e.Event + "\n")
		}
		if e.ID != "" {
			frame.WriteString("id: " + e.ID + "\n")
		}
		if e.HasData {
			writeData()
		}
	} else {
		var original []string
		for _, line := range e.lines {
			key, value, _ := strings.Cut(line, ":")
			if key == "data" {
				original = append(original, strings.TrimPrefix(value, " "))
			}
		}
		same := e.HasData && strings.Join(original, "\n") == e.Data
		emitted := false
		for _, line := range e.lines {
			key, _, _ := strings.Cut(line, ":")
			if key != "data" || same {
				frame.WriteString(line + "\n")
			} else if e.HasData && !emitted {
				if strings.ContainsRune(e.Data, '\r') {
					return ErrStream
				}
				writeData()
				emitted = true
			}
		}
	}
	frame.WriteByte('\n')
	_, err := io.WriteString(w, frame.String())
	return err
}

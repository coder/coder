package scenario

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// Event is one line of a scenario timeline.
type Event struct {
	At     time.Duration
	Source string
	Text   string
}

// Recorder keeps one ordered timeline for every fake in a scenario, so a
// failed test can show what the model, the provisioner and the test did, in
// the order it happened.
type Recorder struct {
	mu     sync.Mutex
	start  time.Time
	events []Event
}

func NewRecorder() *Recorder {
	return &Recorder{start: time.Now()}
}

// Record adds one event from the named source.
func (r *Recorder) Record(source, format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, Event{
		At:     time.Since(r.start),
		Source: source,
		Text:   fmt.Sprintf(format, args...),
	})
}

// Events returns a copy of the timeline so far.
func (r *Recorder) Events() []Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Event(nil), r.events...)
}

// String formats the timeline with one event per line.
func (r *Recorder) String() string {
	var b strings.Builder
	for _, e := range r.Events() {
		_, _ = fmt.Fprintf(&b, "%9.3fs  %-11s  %s\n", e.At.Seconds(), e.Source, e.Text)
	}
	return b.String()
}

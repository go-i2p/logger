package logger

import (
	"bytes"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/sirupsen/logrus"
)

// growStackHook moves the stack of the logging goroutine and overwrites freed stacks
// before the message is formatted.
type growStackHook struct {
	data logrus.Fields
}

func (h *growStackHook) Levels() []logrus.Level { return logrus.AllLevels }

func (h *growStackHook) Fire(e *logrus.Entry) error {
	h.data = e.Data
	fillStack(200)
	runtime.GC()
	var filled sync.WaitGroup
	hold := make(chan struct{})
	for i := range 200 {
		filled.Add(1)
		go func() {
			fillStack(i % 24)
			filled.Done()
			<-hold
		}()
	}
	filled.Wait()
	close(hold)
	return nil
}

//go:noinline
func fillStack(depth int) byte {
	var pad [512]byte
	for i := range pad {
		pad[i] = 0xAA
	}
	if depth > 0 {
		return fillStack(depth-1) + pad[depth]
	}
	return pad[7]
}

type stackError struct{ n int }

func (e *stackError) Error() string { return fmt.Sprint("n", e.n) }

// TestFieldsSurviveStackGrowth verifies that logged values are intact when the stack of
// the caller moves while the message is logged.
func TestFieldsSurviveStackGrowth(t *testing.T) {
	tests := []struct {
		name string
		log  func(l *Logger, n int)
		want string
	}{
		{"WithField", func(l *Logger, n int) { l.WithField("a", n).Info("m") }, "a=%d"},
		{"WithFieldf", func(l *Logger, n int) { l.WithField("a", n).Warnf("m%d", n) }, "msg=m%[1]d a=%[1]d"},
		{"WithFields", func(l *Logger, n int) {
			l.WithFields(Fields{"a": n, "b": [2]int{n, n}}).Info("m")
		}, "a=%[1]d b=\"[%[1]d %[1]d]\""},
		{"WithFieldsf", func(l *Logger, n int) { l.WithFields(Fields{"a": n}).Errorf("m%d", n) }, "msg=m%[1]d a=%[1]d"},
		{"WithError", func(l *Logger, n int) { l.WithError(&stackError{n}).Error("m") }, "error=n%d"},
		{"Chain", func(l *Logger, n int) {
			l.WithField("a", n).WithField("b", n).WithField("c", n).Info("m")
		}, "a=%[1]d b=%[1]d c=%[1]d"},
		{"MixedChain", func(l *Logger, n int) {
			l.WithFields(Fields{"a": 1, "b": n}).WithError(&stackError{n}).WithFields(Fields{"a": n}).Infof("m%d", n)
		}, "msg=m%[1]d a=%[1]d b=%[1]d error=n%[1]d"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for i := range 20 {
				checkStackGrowth(t, tt.log, 1000000+i, tt.want)
			}
		})
	}
}

func checkStackGrowth(t *testing.T, logValue func(*Logger, int), n int, format string) {
	t.Helper()
	hook := &growStackHook{}
	buf := new(bytes.Buffer)
	log := New()
	log.SetOutput(buf)
	log.SetFormatter(&TextFormatter{DisableColors: true, DisableTimestamp: true})
	log.AddHook(hook)

	done := make(chan struct{})
	go func() {
		defer close(done)
		logValue(log, n)
	}()
	<-done

	want := fmt.Sprintf(format, n)
	if !strings.Contains(buf.String(), want) {
		t.Errorf("Expected output to contain %q, got: %s", want, buf.String())
	}
	for key, value := range hook.data {
		if !strings.Contains(fmt.Sprint(value), fmt.Sprint(n)) {
			t.Errorf("Expected field %q kept by a hook to contain %d, got: %v", key, n, value)
		}
	}
}

// TestDisabledEntryStaysOnStack verifies that a message below the log level does not
// move its fields to the heap.
func TestDisabledEntryStaysOnStack(t *testing.T) {
	log := New()
	log.SetLevel(InfoLevel)
	err := errors.New("broken")

	tests := map[string]func(){
		"WithFields": func() { log.WithFields(Fields{"pkg": "logger", "func": "Test"}).Debug("message") },
		"Formatted":  func() { log.WithFields(Fields{"pkg": "logger", "func": "Test"}).Debugf("message %s", "a") },
		"WithField":  func() { log.WithField("pkg", "logger").Debug("message") },
		"WithError":  func() { log.WithError(err).Debug("message") },
	}
	for name, logMessage := range tests {
		if allocs := testing.AllocsPerRun(100, logMessage); allocs != 0 {
			t.Errorf("%s: expected no allocations, got %v", name, allocs)
		}
	}
}

// TestWithNilFields verifies that nil Fields log the message without any field.
func TestWithNilFields(t *testing.T) {
	log := New()
	buf := new(bytes.Buffer)
	log.SetOutput(buf)
	log.SetFormatter(&TextFormatter{DisableColors: true, DisableTimestamp: true})

	log.WithFields(nil).Info("message")
	log.WithFields(nil).WithFields(nil).Info("message")
	if want := strings.Repeat("level=info msg=message\n", 2); buf.String() != want {
		t.Errorf("Expected %q, got %q", want, buf.String())
	}
}

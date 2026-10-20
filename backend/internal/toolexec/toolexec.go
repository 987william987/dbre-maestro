// Package toolexec holds the secret-safe helpers shared by every external
// database tool the platform runs (gh-ost, pt-osc, pt-archiver): credentials
// go to a 0600 client defaults file instead of argv, secret-looking
// environment variables are dropped, captured output is bounded and redacted,
// and the whole process group is terminated on cancel.
package toolexec

import (
	"bytes"
	"errors"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// RenderClientConfig renders a MySQL client defaults file ([client] section)
// so the password never appears on the command line.
func RenderClientConfig(host string, port uint16, user, password string) string {
	return "[client]\nhost=" + quoteConfig(host) + "\nport=" + strconv.Itoa(int(port)) + "\nuser=" + quoteConfig(user) + "\npassword=" + quoteConfig(password) + "\n"
}

func quoteConfig(value string) string {
	value = strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "\n", "\\n", "\r", "\\r").Replace(value)
	return "\"" + value + "\""
}

// SanitizedEnvironment returns the current environment without variables whose
// name looks like it carries a secret.
func SanitizedEnvironment() []string {
	result := []string{}
	for _, item := range os.Environ() {
		key, _, _ := strings.Cut(item, "=")
		upper := strings.ToUpper(key)
		if strings.Contains(upper, "PASSWORD") || strings.Contains(upper, "SECRET") || strings.Contains(upper, "TOKEN") {
			continue
		}
		result = append(result, item)
	}
	return result
}

// Redact replaces every occurrence of password in value.
func Redact(value, password string) string {
	if password == "" {
		return value
	}
	return strings.ReplaceAll(value, password, "[REDACTED]")
}

// ProcessGroupAttr starts the child in its own process group so
// TerminateProcessGroup can signal the tool and everything it spawned.
func ProcessGroupAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}

// TerminateProcessGroup sends SIGTERM to the process group led by pid and, if
// done is not closed within grace, SIGKILL. An already-exited group is not an error.
func TerminateProcessGroup(pid int, done <-chan struct{}, grace time.Duration) error {
	err := syscall.Kill(-pid, syscall.SIGTERM)
	if errors.Is(err, syscall.ESRCH) {
		err = nil
	}
	go func() {
		select {
		case <-done:
		case <-time.After(grace):
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		}
	}()
	return err
}

// TailBuffer keeps only the most recent limit bytes written to it, so the
// latest progress and the final error stay visible when output is large.
type TailBuffer struct {
	buffer    bytes.Buffer
	limit     int
	truncated bool
	mu        sync.Mutex
}

func NewTailBuffer(limit int) *TailBuffer { return &TailBuffer{limit: limit} }

func (b *TailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	original := len(p)
	if b.limit <= 0 {
		b.truncated = b.truncated || original > 0
		return original, nil
	}
	if len(p) >= b.limit {
		b.buffer.Reset()
		_, _ = b.buffer.Write(p[len(p)-b.limit:])
		b.truncated = b.truncated || original > b.limit
		return original, nil
	}
	overflow := b.buffer.Len() + len(p) - b.limit
	if overflow > 0 {
		retained := append([]byte(nil), b.buffer.Bytes()[overflow:]...)
		b.buffer.Reset()
		_, _ = b.buffer.Write(retained)
		b.truncated = true
	}
	_, _ = b.buffer.Write(p)
	return original, nil
}
func (b *TailBuffer) String() string  { b.mu.Lock(); defer b.mu.Unlock(); return b.buffer.String() }
func (b *TailBuffer) Truncated() bool { b.mu.Lock(); defer b.mu.Unlock(); return b.truncated }

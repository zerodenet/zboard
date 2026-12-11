package plugins

import (
	"bytes"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/zerodenet/zboard/backend/internal/model"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	maxPluginLogEntries   = 200
	maxPluginLogLineBytes = 2048
	maxPluginDetailBytes  = 240
)

var (
	pluginLogSecretBearer = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{8,}`)
	pluginLogSecretKV     = regexp.MustCompile(`(?i)\b(token|password|passwd|secret|api[_-]?key|access[_-]?token|refresh[_-]?token|private[_-]?key|zboard_plugin_host_token)\s*([:=])\s*([^\s,"'&;]{4,})`)
)

// PluginLogEntry is a bounded, sanitized runtime log line captured from a plugin process.
type PluginLogEntry struct {
	Timestamp time.Time `json:"timestamp"`
	Stream    string    `json:"stream"`
	Message   string    `json:"message"`
}

// PluginLogsView is the read-only administrative snapshot of a plugin's in-memory log ring buffer.
type PluginLogsView struct {
	PluginID  string           `json:"plugin_id"`
	Lines     []PluginLogEntry `json:"lines"`
	Truncated bool             `json:"truncated"`
}

type pluginLogBuffer struct {
	mu        sync.Mutex
	entries   []PluginLogEntry
	truncated bool
}

func (b *pluginLogBuffer) append(stream, message string) {
	if b == nil {
		return
	}
	clean := sanitizePluginLogLine(message, maxPluginLogLineBytes)
	if clean == "" {
		return
	}
	if stream == "" {
		stream = "host"
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.entries) >= maxPluginLogEntries {
		copy(b.entries, b.entries[1:])
		b.entries[len(b.entries)-1] = PluginLogEntry{
			Timestamp: time.Now().UTC(),
			Stream:    stream,
			Message:   clean,
		}
		b.truncated = true
		return
	}
	b.entries = append(b.entries, PluginLogEntry{
		Timestamp: time.Now().UTC(),
		Stream:    stream,
		Message:   clean,
	})
}

func (b *pluginLogBuffer) snapshot() ([]PluginLogEntry, bool) {
	if b == nil {
		return []PluginLogEntry{}, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.entries) == 0 {
		return []PluginLogEntry{}, b.truncated
	}
	out := make([]PluginLogEntry, len(b.entries))
	copy(out, b.entries)
	return out, b.truncated
}

func (b *pluginLogBuffer) recentDiagnostic() string {
	if b == nil {
		return ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := len(b.entries) - 1; i >= 0; i-- {
		if b.entries[i].Stream == "stderr" || b.entries[i].Stream == "host" {
			return truncatePluginText(b.entries[i].Message, maxPluginDetailBytes)
		}
	}
	return ""
}

type pluginLogWriter struct {
	buf    *pluginLogBuffer
	stream string
	mu     sync.Mutex
	line   bytes.Buffer
}

func newPluginLogWriter(buf *pluginLogBuffer, stream string) *pluginLogWriter {
	return &pluginLogWriter{buf: buf, stream: stream}
}

func (w *pluginLogWriter) Write(p []byte) (int, error) {
	if w == nil || w.buf == nil {
		return len(p), nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, b := range p {
		if b == '\n' {
			w.flushLocked()
			continue
		}
		if b == '\r' {
			continue
		}
		if w.line.Len() < maxPluginLogLineBytes {
			w.line.WriteByte(b)
		}
		if w.line.Len() >= maxPluginLogLineBytes {
			w.flushLocked()
		}
	}
	return len(p), nil
}

func (w *pluginLogWriter) Flush() {
	if w == nil || w.buf == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.flushLocked()
}

func (w *pluginLogWriter) flushLocked() {
	if w.line.Len() == 0 {
		return
	}
	text := w.line.String()
	w.line.Reset()
	w.buf.append(w.stream, text)
}

func sanitizePluginLogLine(raw string, limit int) string {
	raw = strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, raw)
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	raw = pluginLogSecretBearer.ReplaceAllString(raw, "$1 [REDACTED]")
	raw = pluginLogSecretKV.ReplaceAllString(raw, "$1$2[REDACTED]")
	return truncatePluginText(raw, limit)
}

func truncatePluginText(s string, limit int) string {
	if limit <= 0 || len(s) <= limit {
		return s
	}
	if limit <= 3 {
		return s[:limit]
	}
	return strings.TrimSpace(s[:limit-3]) + "..."
}

func sanitizePluginRPCDetail(err error, fallbackMessage string) string {
	if msg := sanitizePluginLogLine(fallbackMessage, maxPluginDetailBytes); msg != "" {
		return msg
	}
	if err == nil {
		return ""
	}
	if st, ok := status.FromError(err); ok {
		switch st.Code() {
		case codes.InvalidArgument, codes.FailedPrecondition, codes.OutOfRange, codes.PermissionDenied, codes.Unauthenticated, codes.NotFound, codes.AlreadyExists, codes.Aborted, codes.Unknown:
			return sanitizePluginLogLine(st.Message(), maxPluginDetailBytes)
		}
	}
	return ""
}

func (m *Manager) logBuffer(id string) *pluginLogBuffer {
	if m == nil || id == "" {
		return nil
	}
	m.logsMu.RLock()
	buf := m.logs[id]
	m.logsMu.RUnlock()
	if buf != nil {
		return buf
	}
	m.logsMu.Lock()
	defer m.logsMu.Unlock()
	if m.logs == nil {
		m.logs = map[string]*pluginLogBuffer{}
	}
	if existing := m.logs[id]; existing != nil {
		return existing
	}
	buf = &pluginLogBuffer{}
	m.logs[id] = buf
	return buf
}

func (m *Manager) recordLog(id, stream, message string) {
	if buf := m.logBuffer(id); buf != nil {
		buf.append(stream, message)
	}
}

// Logs returns the bounded in-memory runtime log buffer for an installed plugin.
func (m *Manager) Logs(id string) (PluginLogsView, error) {
	var row model.PluginInstallation
	if err := m.db.First(&row, "id = ?", id).Error; err != nil {
		return PluginLogsView{}, err
	}
	m.logsMu.RLock()
	buf := m.logs[id]
	m.logsMu.RUnlock()
	lines, truncated := buf.snapshot()
	return PluginLogsView{
		PluginID:  id,
		Lines:     lines,
		Truncated: truncated,
	}, nil
}

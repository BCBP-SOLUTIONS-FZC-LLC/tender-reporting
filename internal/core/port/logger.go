// Package port holds the interfaces the core uses to reach the outside: the logger, the metrics, the clock and the
// transaction runner here, and each module's repositories and peers in its own file.
package port

type Logger interface {
	Debug(msg string, fields map[string]any)
	Info(msg string, fields map[string]any)
	Warn(msg string, fields map[string]any)
	Error(msg string, fields map[string]any)
}

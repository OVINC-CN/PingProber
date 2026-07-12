package logging

import (
	"log"
	"os"
)

// Logger is the logging contract used by the application. Keeping this
// interface small makes the current standard-library implementation easy to
// replace without coupling business packages to a specific logging library.
// Implementations must be safe for concurrent use.
type Logger interface {
	Infof(format string, args ...any)
	Warnf(format string, args ...any)
	Errorf(format string, args ...any)
}

// StdLogger writes leveled, text-formatted log lines to stdout.
type StdLogger struct {
	logger *log.Logger
}

// NewStdout returns the default application logger.
func NewStdout() *StdLogger {
	return &StdLogger{
		logger: log.New(os.Stdout, "", log.LstdFlags|log.Lmicroseconds),
	}
}

func (l *StdLogger) Infof(format string, args ...any) {
	l.logger.Printf("[INFO] "+format, args...)
}

func (l *StdLogger) Warnf(format string, args ...any) {
	l.logger.Printf("[WARN] "+format, args...)
}

func (l *StdLogger) Errorf(format string, args ...any) {
	l.logger.Printf("[ERROR] "+format, args...)
}

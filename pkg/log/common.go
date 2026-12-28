package log

import "context"

var Default Logger = NewLogboekLogger()

type loggerContextKey struct{}

// ContextWithLogger returns a ctx whose operation logs through logger.
func ContextWithLogger(ctx context.Context, logger Logger) context.Context {
	return context.WithValue(ctx, loggerContextKey{}, logger)
}

// FromContext returns the logger of ctx, or Default if ctx carries none.
func FromContext(ctx context.Context) Logger {
	if logger, ok := ctx.Value(loggerContextKey{}).(Logger); ok {
		return logger
	}

	return Default
}

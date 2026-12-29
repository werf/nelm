package log

import (
	"context"
)

const (
	SilentLevel  Level = "silent"
	ErrorLevel   Level = "error"
	WarningLevel Level = "warning"
	InfoLevel    Level = "info"
	DebugLevel   Level = "debug"
	TraceLevel   Level = "trace"

	LogColorModeAuto = "auto"
	LogColorModeOff  = "off"
	LogColorModeOn   = "on"
)

var (
	Levels        = []Level{SilentLevel, ErrorLevel, WarningLevel, InfoLevel, DebugLevel, TraceLevel}
	LogColorModes = []string{LogColorModeAuto, LogColorModeOff, LogColorModeOn}
)

type Level string

type Logger interface {
	Trace(ctx context.Context, format string, a ...interface{})
	TraceStruct(ctx context.Context, obj interface{}, format string, a ...interface{})
	TracePush(ctx context.Context, group, format string, a ...interface{})
	TracePop(ctx context.Context, group string)
	Debug(ctx context.Context, format string, a ...interface{})
	DebugPush(ctx context.Context, group, format string, a ...interface{})
	DebugPop(ctx context.Context, group string)
	Info(ctx context.Context, format string, a ...interface{})
	InfoPush(ctx context.Context, group, format string, a ...interface{})
	InfoPop(ctx context.Context, group string)
	Warn(ctx context.Context, format string, a ...interface{})
	WarnPush(ctx context.Context, group, format string, a ...interface{})
	WarnPop(ctx context.Context, group string)
	Error(ctx context.Context, format string, a ...interface{})
	ErrorPush(ctx context.Context, group, format string, a ...interface{})
	ErrorPop(ctx context.Context, group string)
	InfoBlock(ctx context.Context, opts BlockOptions, fn func())
	InfoBlockErr(ctx context.Context, opts BlockOptions, fn func() error) error
	BlockContentWidth(ctx context.Context) int
	SetLevel(ctx context.Context, lvl Level)
	Level(ctx context.Context) Level
	AcceptLevel(ctx context.Context, lvl Level) bool
}

type BlockOptions struct {
	BlockTitle string
}

type RestyLogger struct {
	context context.Context
}

func NewRestyLogger(ctx context.Context) *RestyLogger {
	return &RestyLogger{context: ctx}
}

func (l RestyLogger) Debugf(format string, v ...interface{}) {
	FromContext(l.context).Trace(l.context, format, v...)
}

func (l RestyLogger) Errorf(format string, v ...interface{}) {
	FromContext(l.context).Debug(l.context, format, v...)
}

func (l RestyLogger) Infof(format string, v ...interface{}) {
	FromContext(l.context).Debug(l.context, format, v...)
}

func (l RestyLogger) Warnf(format string, v ...interface{}) {
	FromContext(l.context).Debug(l.context, format, v...)
}

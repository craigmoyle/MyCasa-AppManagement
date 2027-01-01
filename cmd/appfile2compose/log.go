package main

import (
	"log"
	"os"
)

type Logger struct {
	_error *log.Logger
}

func NewLogger() *Logger {
	return &Logger{
		_error: log.New(os.Stderr, "ERROR: ", 0),
	}
}

func (l *Logger) Error(format string, v ...interface{}) {
	l._error.Printf(format, v...)
}

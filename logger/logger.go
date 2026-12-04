/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package logger

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"github.com/rs/zerolog"
)

type LogLevel = zerolog.Level

const (
	DEBUG = zerolog.DebugLevel
	INFO  = zerolog.InfoLevel
	WARN  = zerolog.WarnLevel
	ERROR = zerolog.ErrorLevel
	FATAL = zerolog.FatalLevel
)

var (
	logLevelNames = map[LogLevel]string{
		DEBUG: "DEBUG",
		INFO:  "INFO",
		WARN:  "WARN",
		ERROR: "ERROR",
		FATAL: "FATAL",
	}

	currentLevel      = INFO
	logMessageContent = false
	logger            zerolog.Logger
	fileLogger        zerolog.Logger
	logFile           *os.File
	once              sync.Once
	mu                sync.RWMutex

	// error.log is a high-signal companion to agency.log: it receives only events
	// at errorLogLevel and above, so it can be scanned quickly for problems.
	errorLogger   zerolog.Logger
	errorFile     *os.File
	errorLogLevel = WARN

	// Tracked so RollLogFile can reopen fresh files with the same path/format.
	logFilePath  string
	errorLogPath string
	logJSON      bool

	// The modes the log directory and files are created with
	// (security.permissions.logs); see SetFileModes.
	logDirMode  os.FileMode = 0o700
	logFileMode os.FileMode = 0o600
)

// errorLogName is the high-signal problem log written beside agency.log.
const errorLogName = "error.log"

// osExit is indirected so tests can assert the FATAL path writes to every sink
// before the process exits. Production code always uses os.Exit.
var osExit = os.Exit

// SetErrorLogLevel sets the minimum level (this level and above) that is also
// written to error.log.
func SetErrorLogLevel(level LogLevel) {
	mu.Lock()
	defer mu.Unlock()
	errorLogLevel = level
}

func init() {
	once.Do(func() {
		zerolog.SetGlobalLevel(zerolog.InfoLevel)

		if os.Getenv("LOG_FORMAT") == "json" {
			logger = zerolog.New(os.Stdout).With().Timestamp().Logger()
		} else {
			consoleWriter := zerolog.ConsoleWriter{
				Out:        os.Stdout,
				TimeFormat: "2006-01-02 15:04:05",
				NoColor:    true,

				// Custom formatter to handle multiline strings and JSON objects
				FormatFieldValue: formatFieldValue,
			}
			logger = zerolog.New(consoleWriter).With().Timestamp().Logger()
		}

		fileLogger = zerolog.Logger{}
	})
}

func formatFieldValue(i any) string {
	var s string

	switch val := i.(type) {
	case string:
		s = val
	case []byte:
		s = string(val)
	default:
		return fmt.Sprintf("%v", i)
	}

	if unquoted, err := strconv.Unquote(s); err == nil {
		s = unquoted
	}

	if strings.Contains(s, "\n") {
		return "\n" + s
	}

	if strings.Contains(s, " ") {
		if (strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}")) ||
			(strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]")) {
			return s
		}
		return fmt.Sprintf("%q", s)
	}

	return s
}

func SetLevel(level LogLevel) {
	mu.Lock()
	defer mu.Unlock()
	currentLevel = level
	zerolog.SetGlobalLevel(level)
}

func GetLevel() LogLevel {
	mu.RLock()
	defer mu.RUnlock()
	return currentLevel
}

// GetLogFilePath returns the active agency.log path, or "" when file logging is
// disabled. Used by the WebUI logs endpoint to tail the unified log.
func GetLogFilePath() string {
	mu.RLock()
	defer mu.RUnlock()
	return logFilePath
}

// SetLogMessageContent controls whether message body content is included in log entries.
// When false (default), message text and API request/response bodies are omitted from logs.
func SetLogMessageContent(enabled bool) {
	mu.Lock()
	defer mu.Unlock()
	logMessageContent = enabled
}

// GetLogMessageContent returns whether message body content should be included in log entries.
func GetLogMessageContent() bool {
	mu.RLock()
	defer mu.RUnlock()
	return logMessageContent
}

// SetFileModes sets the exact modes the log directory and log files are
// created with from now on (default 0700 and 0600). Existing files keep
// their mode.
// A zero mode keeps the current one.
func SetFileModes(dirMode, fileMode os.FileMode) {
	mu.Lock()
	defer mu.Unlock()
	if dirMode != 0 {
		logDirMode = dirMode
	}
	if fileMode != 0 {
		logFileMode = fileMode
	}
}

func EnableFileLogging(filePath string, jsonFormat bool) error {
	mu.Lock()
	defer mu.Unlock()
	return enableFileLoggingLocked(filePath, jsonFormat)
}

// enableFileLoggingLocked opens (or reopens) agency.log and its companion
// error.log. Callers must hold mu.
func enableFileLoggingLocked(filePath string, jsonFormat bool) error {
	logDir := filepath.Dir(filePath)
	if _, statErr := os.Stat(logDir); os.IsNotExist(statErr) {
		if err := os.MkdirAll(logDir, logDirMode); err != nil {
			return fmt.Errorf("failed to create log directory: %w", err)
		}
		// Exactly logDirMode, whatever the umask.
		if err := os.Chmod(logDir, logDirMode); err != nil {
			return fmt.Errorf("failed to set log directory mode: %w", err)
		}
	}

	newFile, err := openLogFile(filePath)
	if err != nil {
		return fmt.Errorf("failed to open log file: %w", err)
	}
	if logFile != nil {
		closeLogFile(logFile)
	}
	logFile = newFile
	logFilePath = filePath
	logJSON = jsonFormat
	fileLogger = buildFileLogger(logFile, jsonFormat)

	// error.log lives beside agency.log and captures errorLogLevel and above.
	errorPath := filepath.Join(filepath.Dir(filePath), errorLogName)
	ef, err := openLogFile(errorPath)
	if err != nil {
		return fmt.Errorf("failed to open error log file: %w", err)
	}
	if errorFile != nil {
		closeLogFile(errorFile)
	}
	errorFile = ef
	errorLogPath = errorPath
	errorLogger = buildFileLogger(errorFile, jsonFormat)
	return nil
}

// openLogFile opens path for appending, creating it when missing. A file it
// creates takes exactly logFileMode, whatever the umask; an existing one keeps
// its mode (the gateway sets it at start). Callers must hold mu.
func openLogFile(path string) (*os.File, error) {
	_, statErr := os.Stat(path)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, logFileMode) //nolint:gosec // log path from config, or error.log beside it
	if err != nil {
		return nil, err
	}
	if os.IsNotExist(statErr) {
		if chErr := f.Chmod(logFileMode); chErr != nil {
			closeLogFile(f)
			return nil, chErr
		}
	}
	return f, nil
}

func buildFileLogger(w io.Writer, jsonFormat bool) zerolog.Logger {
	if jsonFormat {
		return zerolog.New(w).With().Timestamp().Caller().Logger()
	}
	fileWriter := zerolog.ConsoleWriter{
		Out:              w,
		TimeFormat:       "2006-01-02 15:04:05",
		NoColor:          true,
		FormatFieldValue: formatFieldValue,
	}
	return zerolog.New(fileWriter).With().Timestamp().Logger()
}

// RollLogFile archives the active log files (agency.log and error.log) into
// date-stamped copies named <YYYYMMDD>-<base>, using each file's last-modified
// date, then reopens fresh active files with the same format. Empty files are
// left in place. It is a no-op when file logging is disabled.
func RollLogFile() error {
	mu.Lock()
	defer mu.Unlock()

	if logFile == nil && errorFile == nil {
		return nil
	}

	paths := make([]string, 0, 2)
	if logFilePath != "" {
		paths = append(paths, logFilePath)
	}
	if errorLogPath != "" {
		paths = append(paths, errorLogPath)
	}

	// Close handles so the files can be renamed, then archive each by its mtime.
	if logFile != nil {
		closeLogFile(logFile)
		logFile = nil
		fileLogger = zerolog.Logger{}
	}
	if errorFile != nil {
		closeLogFile(errorFile)
		errorFile = nil
		errorLogger = zerolog.Logger{}
	}

	var firstErr error
	for _, p := range paths {
		if err := archiveLogByMtime(p); err != nil && firstErr == nil {
			firstErr = err
		}
	}

	// Reopen fresh active files (this reopens both agency.log and error.log).
	if logFilePath != "" {
		if err := enableFileLoggingLocked(logFilePath, logJSON); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// archiveLogByMtime renames path to <dir>/<YYYYMMDD>-<base>, where the date is
// path's last-modified date. Missing or empty files are skipped. If the dated
// target already exists (e.g. a second roll on the same day), path's contents
// are appended to it instead.
func archiveLogByMtime(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if fi.Size() == 0 {
		return nil
	}
	dir := filepath.Dir(path)
	dated := filepath.Join(dir, fi.ModTime().Format("20060102")+"-"+filepath.Base(path))
	if _, err := os.Stat(dated); err == nil {
		return appendAndRemove(path, dated)
	}
	return os.Rename(path, dated)
}

// appendAndRemove appends src to dst then removes src.
func appendAndRemove(src, dst string) error {
	in, err := os.Open(src) //nolint:gosec // rotation of the configured log file within its own dir
	if err != nil {
		return err
	}
	defer closeLogFile(in)
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_APPEND, 0o600) //nolint:gosec // rotation of the configured log file within its own dir
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		closeLogFile(out)
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Remove(src)
}

// closeLogFile closes f and reports a failure on the console, because the file
// sinks may be the very thing being closed.
func closeLogFile(f *os.File) {
	if err := f.Close(); err != nil {
		logger.Warn().Str("file", f.Name()).Err(err).Msg("failed to close log file")
	}
}

// DisableConsole replaces the console logger with a no-op logger.
func DisableConsole() {
	mu.Lock()
	defer mu.Unlock()
	logger = zerolog.Nop()
}

// RedirectForTest replaces the console logger with one that writes to w
// (JSON-encoded events) and returns a function that restores the prior
// logger. Intended for tests that need to assert on log output.
func RedirectForTest(w interface{ Write(p []byte) (int, error) }) func() {
	mu.Lock()
	prev := logger
	prevLevel := currentLevel
	logger = zerolog.New(w).With().Timestamp().Logger()
	currentLevel = DEBUG
	zerolog.SetGlobalLevel(DEBUG)
	mu.Unlock()
	return func() {
		mu.Lock()
		logger = prev
		currentLevel = prevLevel
		zerolog.SetGlobalLevel(prevLevel)
		mu.Unlock()
	}
}

// ParseLevel converts a level string ("debug","info","warn","error") to a LogLevel.
// Returns INFO for unrecognised values.
func ParseLevel(s string) LogLevel {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return DEBUG
	case "warn", "warning":
		return WARN
	case "error":
		return ERROR
	case "fatal":
		return FATAL
	default:
		return INFO
	}
}

func DisableFileLogging() {
	mu.Lock()
	defer mu.Unlock()

	if logFile != nil {
		closeLogFile(logFile)
		logFile = nil
	}
	fileLogger = zerolog.Logger{}
	if errorFile != nil {
		closeLogFile(errorFile)
		errorFile = nil
	}
	errorLogger = zerolog.Logger{}
	// No file is active any more: GetLogFilePath reports none and RollLogFile
	// has nothing to archive or reopen.
	logFilePath, errorLogPath = "", ""
}

func getCallerInfo() (string, int, string) {
	for i := 2; i < 15; i++ {
		pc, file, line, ok := runtime.Caller(i)
		if !ok {
			continue
		}

		fn := runtime.FuncForPC(pc)
		if fn == nil {
			continue
		}

		// bypass common loggers
		if strings.HasSuffix(file, "/logger.go") ||
			strings.HasSuffix(file, "/logger_type.go") ||
			strings.HasSuffix(file, "/log.go") {
			continue
		}

		funcName := fn.Name()
		if strings.HasPrefix(funcName, "runtime.") {
			continue
		}

		return filepath.Base(file), line, filepath.Base(funcName)
	}

	return "???", 0, "???"
}

// callerAt is the call site at pc, as getCallerInfo reports one; getCallerInfo
// itself when pc is 0 or unknown.
func callerAt(pc uintptr) (string, int, string) {
	if pc == 0 {
		return getCallerInfo()
	}
	frame, _ := runtime.CallersFrames([]uintptr{pc}).Next()
	if frame.Function == "" {
		return getCallerInfo()
	}
	return filepath.Base(frame.File), frame.Line, filepath.Base(frame.Function)
}

//nolint:zerologlint
func getEvent(logger zerolog.Logger, level LogLevel) *zerolog.Event {
	switch level {
	case zerolog.DebugLevel:
		return logger.Debug()
	case zerolog.InfoLevel:
		return logger.Info()
	case zerolog.WarnLevel:
		return logger.Warn()
	case zerolog.ErrorLevel:
		return logger.Error()
	case zerolog.FatalLevel:
		// WithLevel(FatalLevel) writes at fatal level WITHOUT zerolog's built-in
		// os.Exit, so every sink (console, agency.log, error.log) receives the line.
		// logMessage performs the single os.Exit(1) after all sinks are written.
		return logger.WithLevel(zerolog.FatalLevel)
	default:
		return logger.Info()
	}
}

func logMessage(level LogLevel, component string, message string, fields map[string]any) {
	logMessageAt(level, component, message, fields, 0)
}

// logMessageAt is logMessage for a line whose call site is pc (from
// runtime.Callers); 0 finds the call site by walking the stack.
func logMessageAt(level LogLevel, component string, message string, fields map[string]any, pc uintptr) {
	// The writers (SetLevel, the file setup, RedirectForTest) change these
	// under mu; read them under it too, so a goroutine logging while the
	// logger is reconfigured does not race.
	mu.RLock()
	minLevel, out, fileOut, errOut, errLevel := currentLevel, logger, fileLogger, errorLogger, errorLogLevel
	mu.RUnlock()

	if level < minLevel {
		return
	}

	callerFile, callerLine, callerFunc := callerAt(pc)

	event := getEvent(out, level)

	// Build combined field with component and caller
	if component != "" {
		event.Str("caller", fmt.Sprintf("%-6s %s:%d (%s)", component, callerFile, callerLine, callerFunc))
	} else {
		event.Str("caller", fmt.Sprintf("<none> %s:%d (%s)", callerFile, callerLine, callerFunc))
	}

	appendFields(event, fields)
	event.Msg(message)

	// Also log to file if enabled
	if fileOut.GetLevel() != zerolog.NoLevel {
		fileEvent := getEvent(fileOut, level)

		if component != "" {
			fileEvent.Str("component", component)
		}

		appendFields(fileEvent, fields)
		fileEvent.Msg(message)
	}

	// Mirror problems (errorLogLevel and above) to error.log for quick scanning.
	if level >= errLevel && errOut.GetLevel() != zerolog.NoLevel {
		errEvent := getEvent(errOut, level)

		if component != "" {
			errEvent.Str("component", component)
		}

		appendFields(errEvent, fields)
		errEvent.Msg(message)
	}

	if level == FATAL {
		osExit(1)
	}
}

func appendFields(event *zerolog.Event, fields map[string]any) {
	for k, v := range fields {
		// Type switch to avoid double JSON serialization of strings
		switch val := v.(type) {
		case string:
			event.Str(k, val)
		case int:
			event.Int(k, val)
		case int64:
			event.Int64(k, val)
		case float64:
			event.Float64(k, val)
		case bool:
			event.Bool(k, val)
		case error:
			// An error is logged by its message. Marshalled as a value, a struct
			// error shows its exported fields and its wrapped error (usually an
			// unexported type) as {}, losing the reason it failed.
			event.AnErr(k, val)
		default:
			event.Interface(k, v) // Fallback for struct, slice and maps
		}
	}
}

func Debug(message string) {
	logMessage(DEBUG, "", message, nil)
}

func DebugC(component string, message string) {
	logMessage(DEBUG, component, message, nil)
}

func Debugf(message string, ss ...any) {
	logMessage(DEBUG, "", fmt.Sprintf(message, ss...), nil)
}

func DebugF(message string, fields map[string]any) {
	logMessage(DEBUG, "", message, fields)
}

func DebugCF(component string, message string, fields map[string]any) {
	logMessage(DEBUG, component, message, fields)
}

func Info(message string) {
	logMessage(INFO, "", message, nil)
}

func InfoC(component string, message string) {
	logMessage(INFO, component, message, nil)
}

func InfoF(message string, fields map[string]any) {
	logMessage(INFO, "", message, fields)
}

func Infof(message string, ss ...any) {
	logMessage(INFO, "", fmt.Sprintf(message, ss...), nil)
}

func InfoCF(component string, message string, fields map[string]any) {
	logMessage(INFO, component, message, fields)
}

func Warn(message string) {
	logMessage(WARN, "", message, nil)
}

func WarnC(component string, message string) {
	logMessage(WARN, component, message, nil)
}

func WarnF(message string, fields map[string]any) {
	logMessage(WARN, "", message, fields)
}

func WarnCF(component string, message string, fields map[string]any) {
	logMessage(WARN, component, message, fields)
}

func Error(message string) {
	logMessage(ERROR, "", message, nil)
}

func ErrorC(component string, message string) {
	logMessage(ERROR, component, message, nil)
}

func Errorf(message string, ss ...any) {
	logMessage(ERROR, "", fmt.Sprintf(message, ss...), nil)
}

func ErrorF(message string, fields map[string]any) {
	logMessage(ERROR, "", message, fields)
}

func ErrorCF(component string, message string, fields map[string]any) {
	logMessage(ERROR, component, message, fields)
}

func Fatal(message string) {
	logMessage(FATAL, "", message, nil)
}

func FatalC(component string, message string) {
	logMessage(FATAL, component, message, nil)
}

func Fatalf(message string, ss ...any) {
	logMessage(FATAL, "", fmt.Sprintf(message, ss...), nil)
}

func FatalF(message string, fields map[string]any) {
	logMessage(FATAL, "", message, fields)
}

func FatalCF(component string, message string, fields map[string]any) {
	logMessage(FATAL, component, message, fields)
}

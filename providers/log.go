package providers

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/genesysflow/go-genesys/contracts"
	facadelog "github.com/genesysflow/go-genesys/facades/log"
	"github.com/genesysflow/go-genesys/log"
)

// LogServiceProvider registers logging services.
type LogServiceProvider struct {
	BaseProvider
}

// logDrivers are the drivers a logging channel may name.
var logDrivers = []string{"console", "file", "json"}

// logLevels are the levels logging.level may name.
var logLevels = []string{"debug", "info", "warn", "warning", "error", "fatal", "panic"}

// Register registers the logging services.
//
// logging.default names a channel; the channel's driver: says how it
// logs. A channel config/logging.yaml does not declare may still be named
// by its driver - console, file or json - as before channels had one.
// An unknown channel or driver, an unknown logging.level and a log file
// that cannot be opened fail the registration, and so the boot, rather
// than logging to the console at info.
func (p *LogServiceProvider) Register(app contracts.Application) error {
	p.app = app

	cfg := app.GetConfig()

	channel := cfg.GetString("logging.default")
	if channel == "" {
		channel = "console"
	}
	driver, err := logDriver(cfg, channel)
	if err != nil {
		return err
	}

	var logger *log.Logger

	switch driver {
	case "file":
		logPath := basePathFor(app, cfg.GetString("logging.channels."+channel+".path"))
		if logPath == "" {
			logPath = basePathFor(app, cfg.GetString("logging.channels.file.path"))
		}
		if logPath == "" {
			logPath = filepath.Join(app.StoragePath(), "logs", "app.log")
		}

		if err := os.MkdirAll(filepath.Dir(logPath), 0755); err != nil {
			return fmt.Errorf("log: channel %q cannot write to %s: %w", channel, logPath, err)
		}
		logger, err = log.NewFile(logPath)
		if err != nil {
			// Falling back to the console would lose the log the
			// operator goes looking for in the file.
			return fmt.Errorf("log: channel %q cannot open %s: %w", channel, logPath, err)
		}

	case "json":
		logger = log.NewJSON()

	default:
		logger = log.New()
	}

	// Set log level from config
	if level := cfg.GetString("logging.level"); level != "" {
		parsed, ok := logLevel(level)
		if !ok {
			return fmt.Errorf("log: logging.level is %q, which is not a level (one of %s)", level, strings.Join(logLevels, ", "))
		}
		logger.SetLevel(parsed)
	}

	app.InstanceType(logger)
	app.BindValue("logger", logger)
	facadelog.SetInstance(logger)
	// The configured logger becomes the application's own, the one
	// app.GetLogger() returns: the request log, the error handler and
	// every framework warning write to it, so LOG_LEVEL and LOG_CHANNEL
	// reach them too. SetLogger is not on contracts.Application, so an
	// application without it keeps its own logger.
	if setter, ok := app.(interface{ SetLogger(contracts.Logger) }); ok {
		setter.SetLogger(logger)
	}

	logManager := log.NewManager()
	app.InstanceType(logManager)
	app.BindValue("log.manager", logManager)

	return nil
}

// Boot bootstraps the logging services.
func (p *LogServiceProvider) Boot(app contracts.Application) error {
	return nil
}

// Provides returns the services this provider registers.
func (p *LogServiceProvider) Provides() []string {
	return []string{
		"logger",
		"log.manager",
	}
}

// logDriver is the driver of the channel logging.default names.
func logDriver(cfg contracts.Config, channel string) (string, error) {
	channels, _ := cfg.Get("logging.channels").(map[string]any)
	if details, ok := channels[channel].(map[string]any); ok {
		driver, _ := details["driver"].(string)
		if driver == "" {
			driver = channel
		}
		if !slices.Contains(logDrivers, driver) {
			return "", fmt.Errorf("log: logging channel %q has unknown driver %q (one of %s)", channel, driver, strings.Join(logDrivers, ", "))
		}
		return driver, nil
	}
	if slices.Contains(logDrivers, channel) {
		return channel, nil
	}
	names := make([]string, 0, len(channels))
	for name := range channels {
		names = append(names, name)
	}
	sort.Strings(names)
	if len(names) == 0 {
		return "", fmt.Errorf("log: logging.default names channel %q, which is not a driver (one of %s) and no channel declares it",
			channel, strings.Join(logDrivers, ", "))
	}
	return "", fmt.Errorf("log: logging.default names channel %q, which is not configured (channels: %s)", channel, strings.Join(names, ", "))
}

// logLevel parses a log level, reporting whether it is one.
func logLevel(level string) (contracts.LogLevel, bool) {
	level = strings.ToLower(strings.TrimSpace(level))
	switch level {
	case "debug", "info", "warn", "warning", "error", "fatal", "panic":
		return parseLogLevel(level), true
	}
	return contracts.LogLevelInfo, false
}

// parseLogLevel parses a string log level.
func parseLogLevel(level string) contracts.LogLevel {
	switch level {
	case "debug":
		return contracts.LogLevelDebug
	case "info":
		return contracts.LogLevelInfo
	case "warn", "warning":
		return contracts.LogLevelWarn
	case "error":
		return contracts.LogLevelError
	case "fatal":
		return contracts.LogLevelFatal
	case "panic":
		return contracts.LogLevelPanic
	default:
		return contracts.LogLevelInfo
	}
}

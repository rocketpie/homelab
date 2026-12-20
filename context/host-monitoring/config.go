package main

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	defaultCheckInterval      = 15 * time.Minute
	defaultCheckMaxAge        = time.Hour
	defaultCommandTimeout     = 15 * time.Second
	defaultRunGrace           = time.Hour
	defaultOverdueGrace       = 2 * time.Hour
	defaultSystemctlBinary    = "/usr/bin/systemctl"
	defaultUpdateLogPath      = "/var/log/unattended-upgrades/unattended-upgrades.log"
	defaultRebootRequiredFile = "/run/reboot-required"
)

type Config struct {
	ListenAddress      string        `json:"listenAddress"`
	CheckInterval      string        `json:"checkInterval"`
	CheckMaxAge        string        `json:"checkMaxAge"`
	CommandTimeout     string        `json:"commandTimeout"`
	RunGrace           string        `json:"runGrace"`
	OverdueGrace       string        `json:"overdueGrace"`
	SystemctlBinary    string        `json:"systemctlBinary"`
	UpdateLogPath      string        `json:"updateLogPath"`
	RebootRequiredFile string        `json:"rebootRequiredFile"`
	Timers             []TimerConfig `json:"timers"`
}

type TimerConfig struct {
	Name    string `json:"name"`
	Timer   string `json:"timer"`
	Service string `json:"service"`
}

type parsedConfig struct {
	ListenAddress      string
	CheckInterval      time.Duration
	CheckMaxAge        time.Duration
	CommandTimeout     time.Duration
	RunGrace           time.Duration
	OverdueGrace       time.Duration
	SystemctlBinary    string
	UpdateLogPath      string
	RebootRequiredFile string
	Timers             []timerConfig
}

type timerConfig struct {
	Name    string
	Timer   string
	Service string
}

func defaultTimerConfigs() []TimerConfig {
	return []TimerConfig{
		{
			Name:    "package list refresh",
			Timer:   "apt-daily.timer",
			Service: "apt-daily.service",
		},
		{
			Name:    "unattended upgrades",
			Timer:   "apt-daily-upgrade.timer",
			Service: "apt-daily-upgrade.service",
		},
	}
}

func loadConfig(path string) (parsedConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return parsedConfig{}, fmt.Errorf("read config: %w", err)
	}

	var raw Config
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&raw); err != nil {
		return parsedConfig{}, fmt.Errorf("decode config: %w", err)
	}
	return parseConfig(raw)
}

func parseConfig(raw Config) (parsedConfig, error) {
	listenAddress := strings.TrimSpace(raw.ListenAddress)
	_, portText, err := net.SplitHostPort(listenAddress)
	if err != nil {
		return parsedConfig{}, fmt.Errorf("listenAddress must be a host:port address")
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return parsedConfig{}, fmt.Errorf("listenAddress port must be between 1 and 65535")
	}

	checkInterval, err := parsePositiveDuration("checkInterval", raw.CheckInterval, defaultCheckInterval)
	if err != nil {
		return parsedConfig{}, err
	}
	checkMaxAge, err := parsePositiveDuration("checkMaxAge", raw.CheckMaxAge, defaultCheckMaxAge)
	if err != nil {
		return parsedConfig{}, err
	}
	commandTimeout, err := parsePositiveDuration("commandTimeout", raw.CommandTimeout, defaultCommandTimeout)
	if err != nil {
		return parsedConfig{}, err
	}
	runGrace, err := parsePositiveDuration("runGrace", raw.RunGrace, defaultRunGrace)
	if err != nil {
		return parsedConfig{}, err
	}
	overdueGrace, err := parsePositiveDuration("overdueGrace", raw.OverdueGrace, defaultOverdueGrace)
	if err != nil {
		return parsedConfig{}, err
	}

	systemctlBinary := strings.TrimSpace(raw.SystemctlBinary)
	if systemctlBinary == "" {
		systemctlBinary = defaultSystemctlBinary
	}
	updateLogPath := strings.TrimSpace(raw.UpdateLogPath)
	if updateLogPath == "" {
		updateLogPath = defaultUpdateLogPath
	}
	rebootRequiredFile := strings.TrimSpace(raw.RebootRequiredFile)
	if rebootRequiredFile == "" {
		rebootRequiredFile = defaultRebootRequiredFile
	}

	rawTimers := raw.Timers
	if len(rawTimers) == 0 {
		rawTimers = defaultTimerConfigs()
	}
	timers := make([]timerConfig, 0, len(rawTimers))
	seenNames := make(map[string]bool, len(rawTimers))
	for _, rawTimer := range rawTimers {
		name := strings.TrimSpace(rawTimer.Name)
		timer := strings.TrimSpace(rawTimer.Timer)
		service := strings.TrimSpace(rawTimer.Service)
		if name == "" || timer == "" || service == "" {
			return parsedConfig{}, fmt.Errorf("timer entries require name, timer, and service")
		}
		if seenNames[name] {
			return parsedConfig{}, fmt.Errorf("duplicate timer check %q", name)
		}
		seenNames[name] = true
		timers = append(timers, timerConfig{
			Name:    name,
			Timer:   timer,
			Service: service,
		})
	}

	return parsedConfig{
		ListenAddress:      listenAddress,
		CheckInterval:      checkInterval,
		CheckMaxAge:        checkMaxAge,
		CommandTimeout:     commandTimeout,
		RunGrace:           runGrace,
		OverdueGrace:       overdueGrace,
		SystemctlBinary:    systemctlBinary,
		UpdateLogPath:      updateLogPath,
		RebootRequiredFile: rebootRequiredFile,
		Timers:             timers,
	}, nil
}

func parsePositiveDuration(field, value string, fallback time.Duration) (time.Duration, error) {
	if strings.TrimSpace(value) == "" {
		return fallback, nil
	}
	duration, err := time.ParseDuration(value)
	if err != nil || duration <= 0 {
		return 0, fmt.Errorf("%s must be a positive duration", field)
	}
	return duration, nil
}

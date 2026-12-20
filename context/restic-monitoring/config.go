package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	defaultCheckInterval    = 15 * time.Minute
	defaultCheckMaxAge      = 6 * time.Hour
	defaultCommandTimeout   = 2 * time.Minute
	defaultResticBinary     = "/usr/bin/restic"
	defaultSystemctlBinary  = "/usr/bin/systemctl"
	defaultRcloneService    = "rclone-sync.service"
	defaultRcloneStaleAfter = 48 * time.Hour
)

type Config struct {
	ListenAddress   string        `json:"listenAddress"`
	CheckInterval   string        `json:"checkInterval"`
	CheckMaxAge     string        `json:"checkMaxAge"`
	CommandTimeout  string        `json:"commandTimeout"`
	ResticBinary    string        `json:"resticBinary"`
	SystemctlBinary string        `json:"systemctlBinary"`
	Rclone          *RcloneConfig `json:"rclone"`
	Repositories    []RepoConfig  `json:"repositories"`
}

type RcloneConfig struct {
	Service    string `json:"service"`
	StaleAfter string `json:"staleAfter"`
}

type RepoConfig struct {
	Repo              string `json:"repo"`
	LocalPath         string `json:"localPath"`
	PasswordEnvFile   string `json:"passwordEnvFile"`
	StaleWarningAfter string `json:"staleWarningAfter"`
}

type parsedConfig struct {
	ListenAddress   string
	CheckInterval   time.Duration
	CheckMaxAge     time.Duration
	CommandTimeout  time.Duration
	ResticBinary    string
	SystemctlBinary string
	Rclone          rcloneConfig
	Repositories    []repositoryConfig
}

type rcloneConfig struct {
	Service    string
	StaleAfter time.Duration
}

type repositoryConfig struct {
	Repo              string
	LocalPath         string
	PasswordEnvFile   string
	StaleWarningAfter time.Duration
}

var staleAgePattern = regexp.MustCompile(`^[1-9][0-9]*[hd]$`)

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

	resticBinary := strings.TrimSpace(raw.ResticBinary)
	if resticBinary == "" {
		resticBinary = defaultResticBinary
	}
	systemctlBinary := strings.TrimSpace(raw.SystemctlBinary)
	if systemctlBinary == "" {
		systemctlBinary = defaultSystemctlBinary
	}

	rclone := rcloneConfig{Service: defaultRcloneService, StaleAfter: defaultRcloneStaleAfter}
	if raw.Rclone != nil {
		if service := strings.TrimSpace(raw.Rclone.Service); service != "" {
			rclone.Service = service
		}
		if strings.TrimSpace(raw.Rclone.StaleAfter) != "" {
			staleAfter, err := parseStaleAge(raw.Rclone.StaleAfter)
			if err != nil {
				return parsedConfig{}, fmt.Errorf("rclone: %w", err)
			}
			rclone.StaleAfter = staleAfter
		}
	}
	if len(raw.Repositories) == 0 {
		return parsedConfig{}, fmt.Errorf("repositories must contain at least one entry")
	}

	repositories := make([]repositoryConfig, 0, len(raw.Repositories))
	seen := make(map[string]bool, len(raw.Repositories))
	for _, repo := range raw.Repositories {
		repoName := strings.TrimSpace(repo.Repo)
		localPath := strings.TrimSpace(repo.LocalPath)
		passwordEnvFile := strings.TrimSpace(repo.PasswordEnvFile)
		if repoName == "" || localPath == "" || passwordEnvFile == "" {
			return parsedConfig{}, fmt.Errorf("repository entries require repo, localPath, and passwordEnvFile")
		}
		if seen[repoName] {
			return parsedConfig{}, fmt.Errorf("duplicate repository %q", repoName)
		}
		seen[repoName] = true

		staleWarningAfter, err := parseStaleAge(repo.StaleWarningAfter)
		if err != nil {
			return parsedConfig{}, fmt.Errorf("repository %q: %w", repoName, err)
		}
		repositories = append(repositories, repositoryConfig{
			Repo:              repoName,
			LocalPath:         localPath,
			PasswordEnvFile:   passwordEnvFile,
			StaleWarningAfter: staleWarningAfter,
		})
	}

	return parsedConfig{
		ListenAddress:   listenAddress,
		CheckInterval:   checkInterval,
		CheckMaxAge:     checkMaxAge,
		CommandTimeout:  commandTimeout,
		ResticBinary:    resticBinary,
		SystemctlBinary: systemctlBinary,
		Rclone:          rclone,
		Repositories:    repositories,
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

// parseStaleAge accepts positive integer durations with an h or d suffix.
func parseStaleAge(value string) (time.Duration, error) {
	value = strings.TrimSpace(value)
	if !staleAgePattern.MatchString(value) {
		return 0, fmt.Errorf("staleWarningAfter must be a positive duration ending in h or d")
	}

	unit := value[len(value)-1]
	amountText := value[:len(value)-1]
	amount, err := strconv.ParseInt(amountText, 10, 64)
	if err != nil || amount <= 0 {
		return 0, fmt.Errorf("staleWarningAfter must be a positive duration ending in h or d")
	}

	unitDuration := time.Hour
	if unit == 'd' {
		unitDuration = 24 * time.Hour
	}
	if amount > math.MaxInt64/int64(unitDuration) {
		return 0, fmt.Errorf("staleWarningAfter is too large")
	}
	return time.Duration(amount) * unitDuration, nil
}

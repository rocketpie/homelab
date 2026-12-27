package kuma

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	StatusDown        = "down"
	StatusUp          = "up"
	StatusPending     = "pending"
	StatusMaintenance = "maintenance"
	StatusUnknown     = "unknown"

	maxMetricsBytes = 8 << 20
	cacheTTL        = 5 * time.Second
)

var labelPattern = regexp.MustCompile(`([a-zA-Z_][a-zA-Z0-9_]*)="((?:\\.|[^"\\])*)"`)

// Monitor is one Kuma monitor joined by monitor_name.
type Monitor struct {
	Name           string   `json:"name"`
	Status         string   `json:"status"`
	ResponseTimeMs *float64 `json:"responseTimeMs,omitempty"`
	Uptime1d       *float64 `json:"uptime1d,omitempty"`
}

type Source interface {
	Monitors(ctx context.Context) ([]Monitor, error)
}

type Client struct {
	metricsURL string
	username   string
	apiKey     string
	httpClient *http.Client

	mu       sync.Mutex
	cached   []Monitor
	cachedAt time.Time
}

func New(baseURL, apiKey, username string) *Client {
	if username == "" {
		username = "api"
	}
	return &Client{
		metricsURL: strings.TrimRight(baseURL, "/") + "/metrics",
		username:   username,
		apiKey:     apiKey,
		httpClient: &http.Client{Timeout: 5 * time.Second},
	}
}

func (c *Client) Monitors(ctx context.Context) ([]Monitor, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.cached != nil && time.Since(c.cachedAt) < cacheTTL {
		return cloneMonitors(c.cached), nil
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.metricsURL, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "text/plain")
	if c.apiKey != "" {
		request.SetBasicAuth(c.username, c.apiKey)
	}

	response, err := c.httpClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("fetch kuma metrics: %w", err)
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("kuma metrics returned HTTP %d", response.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(response.Body, maxMetricsBytes))
	if err != nil {
		return nil, fmt.Errorf("read kuma metrics: %w", err)
	}

	monitors, err := ParseMetrics(body)
	if err != nil {
		return nil, err
	}
	c.cached = monitors
	c.cachedAt = time.Now()
	return cloneMonitors(monitors), nil
}

// ParseMetrics reads the Prometheus text exposed by Kuma. Only the status,
// current response time, and 1-day uptime ratio are used.
func ParseMetrics(data []byte) ([]Monitor, error) {
	type record struct {
		monitor   Monitor
		hasStatus bool
	}
	records := map[string]*record{}

	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 0, 64*1024), maxMetricsBytes)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		metric, labels, value, ok := parseSample(line)
		if !ok {
			continue
		}
		name := labels["monitor_name"]
		if name == "" {
			continue
		}

		entry := records[name]
		if entry == nil {
			entry = &record{}
			records[name] = entry
		}

		switch metric {
		case "monitor_status":
			entry.monitor.Name = name
			entry.monitor.Status = statusFromValue(value)
			entry.hasStatus = true
		case "monitor_response_time":
			entry.monitor.Name = name
			responseTime := value
			entry.monitor.ResponseTimeMs = &responseTime
		case "monitor_uptime_ratio":
			if labels["window"] == "1d" {
				entry.monitor.Name = name
				uptime := value
				entry.monitor.Uptime1d = &uptime
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan kuma metrics: %w", err)
	}

	monitors := make([]Monitor, 0, len(records))
	for _, entry := range records {
		if !entry.hasStatus {
			continue
		}
		if entry.monitor.Status == "" {
			entry.monitor.Status = StatusUnknown
		}
		monitors = append(monitors, entry.monitor)
	}
	sort.Slice(monitors, func(i, j int) bool { return monitors[i].Name < monitors[j].Name })
	return monitors, nil
}

func parseSample(line string) (string, map[string]string, float64, bool) {
	index := strings.IndexAny(line, "{ \t")
	if index <= 0 {
		return "", nil, 0, false
	}

	metric := line[:index]
	rest := line[index:]
	labels := map[string]string{}

	if strings.HasPrefix(rest, "{") {
		end := closingBrace(rest)
		if end < 0 {
			return "", nil, 0, false
		}
		for _, match := range labelPattern.FindAllStringSubmatch(rest[1:end], -1) {
			labels[match[1]] = unescapeLabel(match[2])
		}
		rest = rest[end+1:]
	}

	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return "", nil, 0, false
	}
	value, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return "", nil, 0, false
	}
	return metric, labels, value, true
}

func closingBrace(input string) int {
	inQuotes := false
	escaped := false
	for index, char := range input {
		if escaped {
			escaped = false
			continue
		}
		if inQuotes && char == '\\' {
			escaped = true
			continue
		}
		if char == '"' {
			inQuotes = !inQuotes
			continue
		}
		if char == '}' && !inQuotes {
			return index
		}
	}
	return -1
}

func unescapeLabel(input string) string {
	var result strings.Builder
	for index := 0; index < len(input); index++ {
		if input[index] == '\\' && index+1 < len(input) {
			index++
			switch input[index] {
			case 'n':
				result.WriteByte('\n')
			default:
				result.WriteByte(input[index])
			}
			continue
		}
		result.WriteByte(input[index])
	}
	return result.String()
}

func statusFromValue(value float64) string {
	switch int(math.Round(value)) {
	case 0:
		return StatusDown
	case 1:
		return StatusUp
	case 2:
		return StatusPending
	case 3:
		return StatusMaintenance
	default:
		return StatusUnknown
	}
}

func cloneMonitors(input []Monitor) []Monitor {
	output := make([]Monitor, len(input))
	for index, monitor := range input {
		output[index] = monitor
		if monitor.ResponseTimeMs != nil {
			value := *monitor.ResponseTimeMs
			output[index].ResponseTimeMs = &value
		}
		if monitor.Uptime1d != nil {
			value := *monitor.Uptime1d
			output[index].Uptime1d = &value
		}
	}
	return output
}

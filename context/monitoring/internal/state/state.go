package state

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	maxRemoteContractBytes = 1 << 20
	remoteContractTimeout  = 2 * time.Second
)

// Contract is one published JSON document. Keep the file names stable: they are
// the interface between collectors and the app.
type Contract struct {
	Key   string `json:"key"`
	File  string `json:"file"`
	Label string `json:"label"`

	schemaVersion int
}

var Contracts = []Contract{
	{Key: "inventoryDeclared", File: "inventory.declared.json", Label: "Declared inventory", schemaVersion: 2},
	{Key: "inventoryObserved", File: "inventory.observed.json", Label: "Observed inventory", schemaVersion: 1},
	{Key: "backups", File: "backups.json", Label: "Backups", schemaVersion: 1},
	{Key: "security", File: "security.json", Label: "Security", schemaVersion: 1},
}

type ContractError struct {
	File  string `json:"file"`
	Error string `json:"error"`
}

type State struct {
	SchemaVersion int                        `json:"schemaVersion"`
	ReadAt        string                     `json:"readAt"`
	Contracts     []Contract                 `json:"contracts"`
	Documents     map[string]json.RawMessage `json:"documents"`
	Errors        []ContractError            `json:"errors"`
}

// Read loads the snapshot volume. Missing files are normal before the producers
// are deployed; unreadable or unsupported files are reported without leaking
// filesystem paths.
func Read(dir string, now time.Time) State {
	return read(context.Background(), dir, "", nil, now)
}

// ReadWithBackupsURL reads local contracts while fetching backups.json from a
// read-only HTTP endpoint. An empty URL keeps the local-file behavior.
func ReadWithBackupsURL(ctx context.Context, dir, backupsURL string, client *http.Client, now time.Time) State {
	return read(ctx, dir, strings.TrimSpace(backupsURL), client, now)
}

func read(ctx context.Context, dir, backupsURL string, client *http.Client, now time.Time) State {
	result := State{
		SchemaVersion: 1,
		ReadAt:        now.UTC().Format(time.RFC3339),
		Contracts:     Contracts,
		Documents:     map[string]json.RawMessage{},
		Errors:        []ContractError{},
	}

	for _, contract := range Contracts {
		if contract.Key == "backups" && backupsURL != "" {
			data, err := fetchRemoteContract(ctx, backupsURL, client)
			if err != nil {
				result.Errors = append(result.Errors, ContractError{
					File:  contract.File,
					Error: "remote source unavailable",
				})
				continue
			}
			addContract(&result, contract, data)
			continue
		}

		data, err := os.ReadFile(filepath.Join(dir, contract.File))
		if err != nil {
			if !os.IsNotExist(err) {
				result.Errors = append(result.Errors, ContractError{
					File:  contract.File,
					Error: "unreadable or invalid JSON",
				})
			}
			continue
		}
		addContract(&result, contract, data)
	}

	return result
}

func fetchRemoteContract(ctx context.Context, address string, client *http.Client) ([]byte, error) {
	if client == nil {
		client = &http.Client{Timeout: remoteContractTimeout}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %d", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxRemoteContractBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxRemoteContractBytes {
		return nil, fmt.Errorf("contract too large")
	}
	return data, nil
}

func addContract(result *State, contract Contract, data []byte) {
	var meta struct {
		SchemaVersion int `json:"schemaVersion"`
	}
	if err := json.Unmarshal(data, &meta); err != nil || meta.SchemaVersion != contract.schemaVersion {
		result.Errors = append(result.Errors, ContractError{
			File:  contract.File,
			Error: "missing or unsupported schemaVersion",
		})
		return
	}

	var probe map[string]json.RawMessage
	if err := json.Unmarshal(data, &probe); err != nil {
		result.Errors = append(result.Errors, ContractError{
			File:  contract.File,
			Error: "unreadable or invalid JSON",
		})
		return
	}

	result.Documents[contract.Key] = json.RawMessage(data)
}

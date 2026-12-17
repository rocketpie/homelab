package state

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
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
	result := State{
		SchemaVersion: 1,
		ReadAt:        now.UTC().Format(time.RFC3339),
		Contracts:     Contracts,
		Documents:     map[string]json.RawMessage{},
		Errors:        []ContractError{},
	}

	for _, contract := range Contracts {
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

		var meta struct {
			SchemaVersion int `json:"schemaVersion"`
		}
		if err := json.Unmarshal(data, &meta); err != nil || meta.SchemaVersion != contract.schemaVersion {
			result.Errors = append(result.Errors, ContractError{
				File:  contract.File,
				Error: "missing or unsupported schemaVersion",
			})
			continue
		}

		var probe map[string]json.RawMessage
		if err := json.Unmarshal(data, &probe); err != nil {
			result.Errors = append(result.Errors, ContractError{
				File:  contract.File,
				Error: "unreadable or invalid JSON",
			})
			continue
		}

		result.Documents[contract.Key] = json.RawMessage(data)
	}

	return result
}

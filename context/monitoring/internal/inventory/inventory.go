package inventory

import (
	"encoding/json"
	"errors"
	"fmt"
)

var ErrMissing = errors.New("inventory.declared.json has not been published")

// Declared is the subset of inventory.declared.json the rack needs.
type Declared struct {
	SchemaVersion int    `json:"schemaVersion"`
	GeneratedAt   string `json:"generatedAt"`
	Commit        string `json:"commit"`
	Hosts         []Host `json:"hosts"`
}

type Host struct {
	ID               string            `json:"id"`
	Role             string            `json:"role"`
	Exposure         string            `json:"exposure"`
	Managed          bool              `json:"managed"`
	Services         []string          `json:"services"`
	DeclaredImages   map[string]string `json:"declaredImages"`
	DeclaredVersions map[string]string `json:"declaredVersions"`
}

func Parse(raw json.RawMessage) (Declared, error) {
	if len(raw) == 0 {
		return Declared{}, ErrMissing
	}

	var declared Declared
	if err := json.Unmarshal(raw, &declared); err != nil {
		return Declared{}, fmt.Errorf("parse declared inventory: %w", err)
	}
	if declared.SchemaVersion != 1 {
		return Declared{}, fmt.Errorf("unsupported inventory schema version %d", declared.SchemaVersion)
	}
	return declared, nil
}

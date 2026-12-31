package convert

import (
	"encoding/json"
	"os"
)

type jobMeta struct {
	InputPath string  `json:"input_path"`
	Options   Options `json:"options"`
}

func (m jobMeta) save(path string) error {
	b, err := json.Marshal(m)
	if err != nil { return err }
	return os.WriteFile(path, b, 0o644)
}

func loadMeta(path string) (jobMeta, error) {
	b, err := os.ReadFile(path)
	if err != nil { return jobMeta{}, err }
	var m jobMeta
	if err := json.Unmarshal(b, &m); err != nil { return jobMeta{}, err }
	return m, nil
}

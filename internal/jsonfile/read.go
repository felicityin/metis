package jsonfile

import (
	"encoding/json"
	"os"
)

func Read[T any](path string) (T, error) {
	var dst T
	data, err := os.ReadFile(path) // #nosec G304 -- caller-selected input file.
	if err == nil {
		err = json.Unmarshal(data, &dst)
	}
	return dst, err
}

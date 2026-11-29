package config

import (
	"bytes"
	"errors"
	"os"

	"gopkg.in/yaml.v3"
)

func isNotExist(err error) bool { return errors.Is(err, os.ErrNotExist) }

func decodeHead(data []byte, out any) error {
	return yaml.NewDecoder(bytes.NewReader(data)).Decode(out)
}

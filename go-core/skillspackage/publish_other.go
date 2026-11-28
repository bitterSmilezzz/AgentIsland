//go:build !darwin

package skillspackage

import (
	"errors"
	"os"
)

func publishDirectory(*os.File, string, *os.File, string, bool) error {
	return errors.New("本平台的技能目录原子发布尚未验证")
}
